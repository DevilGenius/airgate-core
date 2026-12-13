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
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

// RunProbe performs a single diagnostic on the selected physical model. Never
// select another process, credential or model after a rejection.
func (inst *PluginInstance) RunProbe(ctx context.Context, account *sdk.Account, model, prompt string, writer http.ResponseWriter) (sdk.ForwardOutcome, error) {
	if account == nil || account.ID <= 0 || model == "" {
		return sdk.ForwardOutcome{}, errors.New("missing probe account or model")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	description, err := inst.Describe(ctx)
	if err != nil {
		return sdk.ForwardOutcome{}, err
	}
	iface, err := probeInterface(description, account.Type)
	if err != nil {
		return sdk.ForwardOutcome{}, err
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
		return sdk.ForwardOutcome{}, err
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
	out := sdk.ForwardOutcome{Duration: time.Since(start)}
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
	if f := result.Failure; f != nil {
		out.Upstream.Body = result.UpstreamErrorBody()
		out.Reason, out.RetryAfter, out.Upstream.StatusCode = f.Message, f.RetryAfter, f.HTTPStatus
	} else if out.Kind == sdk.OutcomeSuccess {
		out.Upstream.StatusCode = http.StatusOK
	}
	if result.Usage != nil && (result.Evidence == execution.Executed || result.Evidence == execution.PossiblyExecuted) {
		// Diagnostic records carry observed quantities only, never invented
		// model prices. User generation is settled by the routing journal.
		u := &sdk.Usage{Model: model, FirstEventMs: result.Timing.FirstEventMs, FirstTokenMs: result.Timing.FirstTokenMs, WSDialMs: result.Timing.WSDialMs,
			Metadata: map[string]string{"meter_scheme": result.Usage.Scheme, "endpoint": generation.HTTPPaths(iface.Protocol)[0]}}
		add := func(dst *int, raw string) {
			if n, e := strconv.Atoi(raw); e == nil && n > 0 && *dst <= math.MaxInt-n {
				*dst += n
			}
		}
		for _, item := range result.Usage.Items {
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

func probeInterface(d execution.Description, accountType string) (protocol.Interface, error) {
	for _, t := range d.Templates {
		if t.AccountType != accountType {
			continue
		}
		for _, e := range t.Interfaces {
			if e.Transport == "http" && e.Operation == "generate" && len(generation.HTTPPaths(e.Protocol)) > 0 {
				return e.Interface, nil
			}
		}
	}
	return protocol.Interface{}, errors.New("account has no supported text probe interface")
}

type probeSink struct {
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
