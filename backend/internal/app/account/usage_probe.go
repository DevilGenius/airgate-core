package account

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-sdk/execution"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

const usageProbeTimeout = 30 * time.Second

type accountUsageRequest struct {
	ID          int               `json:"id"`
	Credentials map[string]string `json:"credentials"`
}

// A probe may succeed without a snapshot (429), or fail with credential
// diagnostics. Only the status code may be returned to the admin client.
type singleUsageProbe struct {
	info     AccountUsageInfo
	failures []accountUsageError
}

func (p singleUsageProbe) err(id int) error {
	if p.info.RateLimited || accountUsageInfoHasData(p.info) {
		return nil
	}
	for _, failure := range p.failures {
		if failure.ID != id {
			continue
		}
		if status := usageErrorStatus(failure.Message); status != 0 {
			return fmt.Errorf("%w (HTTP %d)", ErrUsageRefresh, status)
		}
	}
	return ErrUsageRefresh
}

// Concurrent reads share a probe. A batch holding the reservation is not a
// completed refresh. Keep the automatic retry delay for a 429 without data.
func (s *accountUsageService) probeSingleUsage(ctx context.Context, item Account, force bool) (AccountUsageInfo, error) {
	key := "single:" + usageCachePlatformKey(item.Platform) + ":" + strconv.Itoa(item.ID)
	v, err, _ := s.probeFlight.Do(key, func() (any, error) {
		if len(s.reserveUsageProbes([]int{item.ID}, force)) == 0 {
			return singleUsageProbe{}, ErrUsageRefreshing
		}
		var result singleUsageProbe
		defer func() { s.finishUsageProbe(item.ID, accountUsageInfoHasData(result.info)) }()
		queryCtx, cancel := context.WithTimeout(context.Background(), usageProbeTimeout)
		defer cancel()
		result = s.fetchSingleAccountUsage(queryCtx, item)
		return result, result.err(item.ID)
	})
	if ctx.Err() != nil {
		return AccountUsageInfo{}, ctx.Err()
	}
	result := v.(singleUsageProbe)
	s.handleSingleAccountUsageErrors(ctx, item, result.failures)
	if err != nil {
		return AccountUsageInfo{}, err
	}
	s.updateAccountUsageCache(ctx, item.Platform, item.ID, result.info)
	s.applyUsageLimits(ctx, item, result.info)
	return result.info, nil
}

func (req accountUsageRequest) probe(ctx context.Context, inst *plugin.PluginInstance) (int, http.Header, []byte, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return 0, nil, nil, err
	}
	return inst.HandleHTTPRequest(ctx, http.MethodPost, "usage/probe", "", nil, body)
}

func (s *accountUsageService) fetchSingleAccountUsage(ctx context.Context, item Account) singleUsageProbe {
	if s.plugins == nil {
		return singleUsageProbe{}
	}
	inst := s.plugins.GetPluginByPlatform(item.Platform)
	if inst == nil || inst.Gateway == nil {
		return singleUsageProbe{}
	}
	req := accountUsageRequest{ID: item.ID, Credentials: accountMaintenanceCredentials(item)}
	status, headers, body, err := req.probe(ctx, inst)
	if err != nil {
		return singleUsageProbe{}
	}
	// Fall back only for plugins without the single-account endpoint.
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		batch, err := json.Marshal([]accountUsageRequest{req})
		if err != nil {
			return singleUsageProbe{}
		}
		status, headers, body, err = inst.HandleHTTPRequest(ctx, http.MethodPost, "usage/accounts", "", nil, batch)
		if err != nil {
			return singleUsageProbe{}
		}
	}
	return parseUsageProbeResponse(item.ID, status, headers, body)
}

// Only an account-specific HTTP 429 is attributable to this account. A direct
// 429 wins even if its body contains no decodable usage or an error object.
func parseUsageProbeResponse(id, status int, headers http.Header, body []byte) singleUsageProbe {
	if status != http.StatusOK && status != http.StatusTooManyRequests {
		return singleUsageProbe{}
	}
	result := decodeSingleUsage(id, body)
	if status == http.StatusTooManyRequests {
		result.info.RateLimited = true
		delay := execution.HTTPFailure(status, headers).Failure.RetryAfter
		result.info.RetryAfterSeconds = max(result.info.RetryAfterSeconds, int64(delay/time.Second))
		result.failures = nil
	}
	return result
}

// Both the direct and batch endpoints can report an account-specific error
// alongside data. Non-429 errors for this account take priority over the data.
func decodeSingleUsage(id int, body []byte) singleUsageProbe {
	var resp struct {
		accountUsagePluginResponse
		AccountUsageInfo
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return singleUsageProbe{}
	}
	if message := strings.TrimSpace(resp.Error); message != "" {
		resp.Errors = append(resp.Errors, accountUsageError{ID: id, Message: message})
	}
	info := resp.AccountUsageInfo
	if resp.Accounts != nil {
		info = resp.Accounts[strconv.Itoa(id)]
	}
	for _, failure := range resp.Errors {
		if failure.ID != id {
			continue
		}
		if usageErrorStatus(failure.Message) != http.StatusTooManyRequests {
			return singleUsageProbe{failures: resp.Errors}
		}
		info.RateLimited = true
	}
	if info.RateLimited {
		resp.Errors = nil
	}
	return singleUsageProbe{info: normalizeAccountUsageInfo(info), failures: resp.Errors}
}

// Token maintenance is best effort: no fallback, credential state changes or
// window-based recovery. Only an explicit rate limit updates the scheduler.
func (s *Service) triggerUsageProbe(ctx context.Context, inst *plugin.PluginInstance, item Account, credentials map[string]string) {
	if inst == nil || inst.Gateway == nil {
		return
	}
	req := accountUsageRequest{ID: item.ID, Credentials: credentials}
	probeCtx, cancel := context.WithTimeout(ctx, usageProbeTimeout)
	defer cancel()
	status, headers, body, err := req.probe(probeCtx, inst)
	if err != nil || status != http.StatusOK && status != http.StatusTooManyRequests {
		slog.Debug("account_usage_probe_failed", sdk.LogFieldAccountID, item.ID, sdk.LogFieldStatus, status, sdk.LogFieldError, err)
		return
	}
	result := parseUsageProbeResponse(item.ID, status, headers, body)
	if len(result.failures) > 0 {
		slog.Debug("account_usage_probe_reported_errors", sdk.LogFieldAccountID, item.ID, "error_count", len(result.failures))
	}
	if result.info.RateLimited {
		s.usage.applyUsageLimits(ctx, item, result.info)
	}
	s.usage.updateAccountUsageCache(ctx, item.Platform, item.ID, result.info)
}
