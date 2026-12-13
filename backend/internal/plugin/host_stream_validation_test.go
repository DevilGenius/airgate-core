package plugin

import (
	"context"

	"io"

	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/DevilGenius/airgate-sdk/protocol/proto"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestHostInvokeStreamValidation(t *testing.T) {
	handle := (&HostService{}).NewPluginHandle("plugin")
	handle.SetCapabilities(map[sdk.Capability]bool{sdk.CapabilityHostInvoke: true})

	emptyMethod := &captureHostInvokeStream{
		ctx:      context.Background(),
		incoming: []*pb.HostStreamFrame{{}},
	}
	if err := handle.InvokeStream(emptyMethod); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty method InvokeStream error = %v", err)
	}

	unknown := &captureHostInvokeStream{
		ctx:      context.Background(),
		incoming: []*pb.HostStreamFrame{{Method: "unknown.stream"}},
	}
	if err := handle.InvokeStream(unknown); status.Code(err) != codes.Unimplemented {
		t.Fatalf("unknown method InvokeStream error = %v", err)
	}

	denied := (&HostService{}).NewPluginHandle("plugin")
	denied.SetCapabilities(map[sdk.Capability]bool{})
	stream := &captureHostInvokeStream{
		ctx:      context.Background(),
		incoming: []*pb.HostStreamFrame{{Method: hostMethodGatewayForward}},
	}
	if err := denied.InvokeStream(stream); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("denied InvokeStream error = %v", err)
	}
}

type captureHostInvokeStream struct {
	ctx      context.Context
	incoming []*pb.HostStreamFrame
	sent     []*pb.HostStreamFrame
}

func (s *captureHostInvokeStream) Send(frame *pb.HostStreamFrame) error {
	s.sent = append(s.sent, frame)
	return nil
}

func (s *captureHostInvokeStream) Recv() (*pb.HostStreamFrame, error) {
	if len(s.incoming) == 0 {
		return nil, io.EOF
	}
	frame := s.incoming[0]
	s.incoming = s.incoming[1:]
	return frame, nil
}

func (s *captureHostInvokeStream) SetHeader(metadata.MD) error  { return nil }
func (s *captureHostInvokeStream) SendHeader(metadata.MD) error { return nil }
func (s *captureHostInvokeStream) SetTrailer(metadata.MD)       {}
func (s *captureHostInvokeStream) Context() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}
func (s *captureHostInvokeStream) SendMsg(any) error { return nil }
func (s *captureHostInvokeStream) RecvMsg(any) error { return nil }
