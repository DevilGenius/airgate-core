package plugin

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/DevilGenius/airgate-sdk/protocol/proto"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestHostGenerationPaymentAndCapacityAreDistinct(t *testing.T) {
	payload, _ := json.Marshal(hostForwardRequest{UserID: 4, Model: "alias", Method: "POST", Path: "/v1/chat/completions", Body: `{"model":"alias"}`})
	for code, want := range map[int]codes.Code{402: codes.FailedPrecondition, 429: codes.ResourceExhausted} {
		h := HostService{BeginGeneration: func(context.Context, string) (HostGenerator, func(int)) {
			return func(context.Context, HostGeneration, func(http.Header, []byte) error) (int, string) {
				return code, http.StatusText(code)
			}, func(int) {}
		}}
		if _, err := h.generate(t.Context(), "client", payload, nil); status.Code(err) != want {
			t.Fatalf("HTTP %d: %v", code, err)
		}
	}
}

func TestHostGenerationUsesBrokerIdentityAndOneExecution(t *testing.T) {
	calls := 0
	var results []int
	h := &HostService{BeginGeneration: func(context.Context, string) (HostGenerator, func(int)) {
		return func(ctx context.Context, req HostGeneration, emit func(http.Header, []byte) error) (int, string) {
			calls++
			if req.Plugin != "client" || req.GroupID != 7 || req.UserID != 4 || req.Model != "alias" || req.Operation != "generate" {
				t.Fatal(req)
			}
			if err := emit(http.Header{"X-Request-Id": []string{"root"}}, []byte("answer")); err != nil {
				t.Fatal(err)
			}
			return 0, ""
		}, func(code int) { results = append(results, code) }
	}}
	handle := h.NewPluginHandle("client")
	handle.SetCapabilities(map[sdk.Capability]bool{sdk.CapabilityForHostMethod(hostMethodGatewayForward): true})
	r := hostForwardRequest{UserID: 4, GroupID: 7, Model: "alias", Method: "POST", Path: "/v1/responses", Body: `{"model":"alias"}`}
	payload, _ := json.Marshal(r)
	reply, err := handle.Invoke(t.Context(), &pb.HostInvokeRequest{Method: hostMethodGatewayForward, Payload: payload})
	if err != nil || calls != 1 || reply.Status != "ok" {
		t.Fatal(reply, err, calls)
	}
	r.Stream = true
	r.Body = `{"model":"alias","stream":true}`
	payload, _ = json.Marshal(r)
	stream := &captureHostInvokeStream{incoming: []*pb.HostStreamFrame{{Method: hostMethodGatewayForward, Payload: payload}}}
	if err := handle.InvokeStream(stream); err != nil || calls != 2 || len(stream.sent) != 2 || !stream.sent[1].Done {
		t.Fatal(stream.sent, calls, err)
	}
	r.Stream = false
	r.APIKeyID = 10
	payload, _ = json.Marshal(r)
	if _, err := h.generate(t.Context(), "client", payload, nil); status.Code(err) != codes.InvalidArgument || calls != 2 {
		t.Fatal("unbound key accepted", err)
	}
	r.APIKeyID = 0
	r.TaskID = 1
	payload, _ = json.Marshal(r)
	if _, err := h.generate(t.Context(), "client", payload, nil); err == nil || calls != 2 {
		t.Fatal("unverified task accepted", err)
	}
	if _, err := h.generate(t.Context(), "client", []byte(`{`), nil); status.Code(err) != codes.InvalidArgument {
		t.Fatal(err)
	}
	if len(results) != 5 || results[4] != 400 || results[0] != 0 || results[1] != 0 || results[2] != 400 || results[3] != 400 {
		t.Fatalf("host observations: %v", results)
	}
}
