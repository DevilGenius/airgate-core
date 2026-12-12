package plugin

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	pb "github.com/DevilGenius/airgate-sdk/protocol/proto"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestHostGenerationUsesBrokerIdentityAndOneExecution(t *testing.T) {
	calls := 0
	h := &HostService{Generate: func(ctx context.Context, req HostGeneration, emit func(http.Header, []byte) error) (int, string) {
		calls++
		if req.Plugin != "client" || req.GroupID != 7 || req.UserID != 4 || req.Model != "alias" || req.Operation != "generate" {
			t.Fatal(req)
		}
		if err := emit(http.Header{"X-Request-Id": []string{"root"}}, []byte("answer")); err != nil {
			t.Fatal(err)
		}
		return 0, ""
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
	if _, err := h.generate(t.Context(), "client", r, nil); status.Code(err) != codes.InvalidArgument || calls != 2 {
		t.Fatal("unbound key accepted", err)
	}
	r.APIKeyID = 0
	r.TaskID = 1
	if _, err := h.generate(t.Context(), "client", r, nil); err == nil || calls != 2 {
		t.Fatal("unverified task accepted", err)
	}
}
