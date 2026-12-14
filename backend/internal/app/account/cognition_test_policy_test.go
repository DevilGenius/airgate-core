package account

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestCognitionTestPolicy(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		enabled                             bool
		pattern, text                       string
		wantUpdate, wantDegraded, wantError bool
	}{
		{"normal", true, "^42$", "42", true, false, false},
		{"degraded", true, "^42$", "41", true, true, true},
		{"empty", true, "^42$", "", true, true, true},
		{"rate-limit", true, "^42$", "", false, false, true},
		{"upstream-error", true, "^42$", "42", false, false, true},
		{"server-error", true, "^42$", "41", false, false, true},
		{"transport-error", true, "^42$", "4", false, false, true},
		{"overflow", true, "^42$", "42", false, false, true},
		{"disabled", false, "[", "41", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			updates := 0
			runtime := newAccountGatewayRuntime(t, &accountFakeGatewayPlugin{platform: "openai",
				handle: func(_ context.Context, method, path, _ string, _ http.Header, _ []byte) (int, http.Header, []byte, error) {
					if method != "GET" || path != "accounts/cognition-test-policy" {
						t.Fatalf("unexpected policy request %s %s", method, path)
					}
					body, _ := json.Marshal(cognitionTestPolicy{Enabled: tc.enabled, Prompt: "compute", Pattern: tc.pattern})
					return 200, nil, body, nil
				},
				execute: func(ctx context.Context, req execution.Request, sink execution.Sink) (execution.Result, error) {
					var body struct {
						Messages []struct {
							Content string `json:"content"`
						} `json:"messages"`
					}
					if err := json.Unmarshal(req.Input.Native.Body, &body); err != nil {
						return execution.Result{}, err
					}
					want := "hi"
					if tc.enabled {
						want = "compute"
					}
					if len(body.Messages) != 1 || body.Messages[0].Content != want {
						t.Errorf("wrong prompt: %s", req.Input.Native.Body)
					}
					for _, ch := range tc.text {
						event, _ := json.Marshal(map[string]any{"type": "response.output_text.delta", "delta": string(ch)})
						if err := sink.Emit(ctx, protocol.Output{Native: &protocol.RawChunk{Data: append(append([]byte("data: "), event...), []byte("\n\n")...)}}); err != nil {
							return execution.Result{}, err
						}
					}
					switch tc.name {
					case "rate-limit":
						return execution.HTTPFailure(http.StatusTooManyRequests, nil).WithUpstreamError([]byte(`{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached"}}`)), nil
					case "server-error":
						return execution.HTTPFailure(http.StatusBadGateway, nil), nil
					case "transport-error":
						return execution.Result{}, errors.New("connection reset")
					case "overflow":
						chunk := protocol.Output{Native: &protocol.RawChunk{Data: make([]byte, 64<<10)}}
						for range 64 {
							if err := sink.Emit(ctx, chunk); err != nil {
								return execution.Result{}, err
							}
						}
					case "upstream-error":
						return execution.Result{Status: execution.Failed, Evidence: execution.Executed, Failure: &execution.Failure{Class: execution.Transient}}, nil
					}
					return execution.Result{Status: execution.Completed, Evidence: execution.Executed}, nil
				},
			})
			defer runtime.cleanup()
			service := NewService(stubRepository{
				findByID: func(context.Context, int, LoadOptions) (Account, error) {
					return Account{ID: 1, Platform: "openai", Type: "apikey"}, nil
				},
				update: func(_ context.Context, _ int, input UpdateInput) (Account, error) {
					updates++
					if input.CognitionDegraded == nil || *input.CognitionDegraded != tc.wantDegraded {
						t.Fatalf("wrong flag: %+v", input)
					}
					return Account{ID: 1}, nil
				},
			}, accountGatewayCatalog{instances: map[string]*plugin.PluginInstance{"openai": runtime.instance}}, nil, nil)
			plan, err := service.PrepareConnectivityTest(t.Context(), 1, "gpt-test", 7)
			if err != nil {
				t.Fatal(err)
			}
			wantPrompt := "hi"
			if tc.enabled {
				wantPrompt = "compute"
			}
			if plan.Prompt != wantPrompt {
				t.Fatalf("display prompt=%q, want %q", plan.Prompt, wantPrompt)
			}
			timing, err := plan.RunWithTiming(t.Context(), httptest.NewRecorder())
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v", err)
			}
			if tc.name == "rate-limit" && err.Error() != "HTTP 429: usage_limit_reached: The usage limit has been reached" {
				t.Fatalf("lost rate limit diagnostic: %v", err)
			}
			if tc.name == "overflow" && err.Error() != "降智检测回复超过采集上限，未修改检测结果" {
				t.Fatalf("unexpected overflow error: %v", err)
			}
			if tc.wantUpdate {
				if updates != 1 || timing.CognitionDegraded == nil || *timing.CognitionDegraded != tc.wantDegraded {
					t.Fatal("missing or incorrect persisted result")
				}
			} else if updates != 0 || timing.CognitionDegraded != nil {
				t.Fatal("inconclusive or disabled test changed flag")
			}
		})
	}
}

func TestCognitionResponseCapture(t *testing.T) {
	w := &cognitionResponseWriter{ResponseWriter: httptest.NewRecorder()}
	wire := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"4\",\"reasoning_content\":\"ignore\"}}]}\n\ndata: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"2\"}}]}\n\n"
	for i := range wire {
		_, _ = w.Write([]byte{wire[i]})
	}
	if w.text() != "42" {
		t.Fatalf("text=%q", w.text())
	}
	_, _ = w.Write(make([]byte, (4<<20)+1))
	if !w.overflow || w.body.Len() > 4<<20 {
		t.Fatal("capture not bounded")
	}
}
