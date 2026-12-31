package plugin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

type ProbeResult struct {
	Execution execution.Result
	Meter     metering.Scheme
	Duration  time.Duration
	Usage     *sdk.Usage
	Kind      sdk.OutcomeKind
}

// RunProbe performs a single diagnostic on the selected physical model. Never
// select another process, credential or model after a rejection.
func (inst *PluginInstance) RunProbe(ctx context.Context, account *sdk.Account, model, prompt string, writer http.ResponseWriter) (ProbeResult, error) {
	if account == nil || account.ID <= 0 || model == "" {
		return ProbeResult{}, errors.New("missing probe account or model")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	description, err := inst.Describe(ctx)
	if err != nil {
		return ProbeResult{}, err
	}
	endpoint, err := probeEndpoint(description, account.Type)
	iface := endpoint.Interface
	if err != nil {
		return ProbeResult{}, err
	}
	body := map[string]any{"model": model, "stream": writer != nil}
	if iface.Protocol == "responses" {
		body["input"] = prompt
	} else {
		body["messages"] = []map[string]string{{"role": "user", "content": prompt}}
		if iface.Protocol == "messages" {
			body["max_tokens"] = 128
		}
	}
	// Keep background health checks small. OAuth Responses can reject
	// output limits entirely, so do not synthesize one for that interface.
	if writer == nil && iface.Protocol != "responses" {
		body["max_tokens"] = 5
	}
	data, err := json.Marshal(body)
	if err != nil {
		return ProbeResult{}, err
	}
	deadline, _ := ctx.Deadline()
	id := sdk.ExtractOrGenerateRequestID(nil)
	req := execution.Request{Interface: iface, RequestID: id, AttemptID: id + ":1", AdapterVersion: "1", Model: model, Deadline: deadline,
		Account: execution.Account{ID: strconv.FormatInt(account.ID, 10), Platform: account.Platform, Type: account.Type, Credentials: maps.Clone(account.Credentials), ProxyURL: account.ProxyURL},
		Input:   protocol.Input{Native: &protocol.RawRequest{Body: data}},
	}
	start := time.Now()
	sink := &probeSink{writer: writer}
	result, err := inst.Execute(ctx, req, sink)
	out := ProbeResult{Execution: result, Duration: time.Since(start)}
	if err == nil {
		err = result.Validate()
	}
	if err != nil {
		out.Kind = sdk.OutcomeStreamAborted
	} else if judgment, ok := scheduler.ExecutionJudgment(result, ""); ok {
		out.Kind = judgment.Kind
	} else {
		out.Kind = sdk.OutcomeClientError
	}
	if result.Usage != nil && (result.Evidence == execution.Executed || result.Evidence == execution.PossiblyExecuted) {
		// Pin the declared execution meter, not a scheme selected by the response.
		for _, meter := range description.MeterSchemes {
			if meter.ID == endpoint.MeterScheme && meter.Version == endpoint.MeterVersion {
				out.Meter = meter
				break
			}
		}
		// Keep observed quantities even when a card is missing. Only Core's
		// captured published prices may supply costs to RecordProbe.
		u := &sdk.Usage{Model: model, FirstEventMs: result.Timing.FirstEventMs, FirstTokenMs: result.Timing.FirstTokenMs, WSDialMs: result.Timing.WSDialMs,
			Metadata: map[string]string{"meter_scheme": result.Usage.Scheme, "endpoint": generation.HTTPPaths(iface.Protocol)[0]}}
		add := func(dst *int, raw string) {
			if n, e := strconv.Atoi(raw); e == nil && n > 0 && *dst <= math.MaxInt-n {
				*dst += n
			}
		}
		for _, item := range result.Usage.Items {
			for dimension, raw := range item.Dimensions {
				if tool, ok := metering.ToolForDimension(dimension); ok {
					key := "tool." + tool + ".count"
					count, _ := strconv.Atoi(u.Metadata[key])
					add(&count, raw)
					if count > 0 {
						u.Metadata[key] = strconv.Itoa(count)
					}
				}
			}
			if tier := item.Attributes["service_tier"]; tier != "" {
				if previous := u.Metadata["service_tier"]; previous != "" && previous != tier {
					tier = "mixed"
				}
				u.Metadata["service_tier"] = tier
			}
			add(&u.InputTokens, item.Dimensions["input"])
			add(&u.OutputTokens, item.Dimensions["output"])
			add(&u.CachedInputTokens, item.Dimensions["cache_read"])
			add(&u.CacheCreationTokens, item.Dimensions["cache_write"])
			add(&u.ReasoningOutputTokens, item.Attributes["reasoning_tokens"])
		}
		out.Usage = u
	}
	return out, err
}

func probeEndpoint(d execution.Description, accountType string) (execution.Endpoint, error) {
	for _, t := range d.Templates {
		if t.AccountType != accountType {
			continue
		}
		for _, e := range t.Interfaces {
			if e.Transport == "http" && e.Operation == "generate" && len(generation.HTTPPaths(e.Protocol)) > 0 {
				return e, nil
			}
		}
	}
	return execution.Endpoint{}, errors.New("account has no supported text probe interface")
}

type probeSink struct {
	execution.DiscardCheckpoints
	writer  http.ResponseWriter
	started bool
}

func (s *probeSink) Emit(ctx context.Context, output protocol.Output) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if output.Native == nil {
		return errors.New("probe requires native output")
	}
	if s.writer == nil {
		return nil
	}
	if !s.started {
		s.writer.Header().Set("Content-Type", "text/event-stream")
		s.started = true
	}
	n, err := s.writer.Write(output.Native.Data)
	if err != nil {
		return err
	}
	if n != len(output.Native.Data) {
		return io.ErrShortWrite
	}
	if flusher, ok := s.writer.(http.Flusher); ok {
		flusher.Flush()
	}
	return nil
}
