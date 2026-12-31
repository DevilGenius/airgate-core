package plugin

import (
	"context"
	"encoding/json/v2"
	"net/http"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/DevilGenius/airgate-sdk/protocol/generation"
	pb "github.com/DevilGenius/airgate-sdk/protocol/proto"
)

// HostGeneration carries the invoking plugin identity from its broker handle,
// never from the payload. A logged-in client is not an API key owner.
type HostGeneration struct {
	Plugin, OriginName string
	UserID, GroupID    int64
	TaskID, APIKeyID   int64
	Operation          string
	Path, Model        string
	Body               []byte
	Stream             bool
}

type HostGenerator func(context.Context, HostGeneration, func(http.Header, []byte) error) (int, string)

func (h *HostService) generate(ctx context.Context, pluginID string, payload []byte, stream pb.CoreInvokeService_InvokeStreamServer) (_ map[string]any, finalErr error) {
	var generate HostGenerator
	var code int
	if h.BeginGeneration != nil {
		var finish func(int)
		generate, finish = h.BeginGeneration(ctx, pluginID)
		defer func() {
			if code == 0 && finalErr != nil {
				switch status.Code(finalErr) {
				case codes.InvalidArgument:
					code = 400
				case codes.PermissionDenied:
					code = 403
				case codes.Canceled:
					code = 499
				default:
					code = 502
				}
			}
			finish(code)
		}()
	}
	var req hostForwardRequest
	if err := decodeHostPayload(payload, &req); err != nil {
		return nil, err
	}
	if stream != nil {
		req.Stream = true
	}
	if pluginID == "" || req.UserID <= 0 || req.GroupID < 0 || req.APIKeyID < 0 || req.TaskID < 0 || req.TaskID == 0 && req.APIKeyID != 0 || req.UpstreamTaskID != "" || req.Method != http.MethodPost || req.Stream != (stream != nil) || req.Model == "" || req.Path == "" {
		return nil, status.Error(codes.InvalidArgument, "invalid generation envelope")
	}
	body := hostForwardBody(req.Body)
	if len(body) == 0 || len(body) > generation.MaxMediaBody {
		return nil, status.Error(codes.InvalidArgument, "invalid generation payload size")
	}
	if generate == nil {
		return nil, status.Error(codes.Unavailable, "generation unavailable")
	}
	operation := "generate"
	originName := h.pluginLabel(pluginID)
	if req.TaskID != 0 {
		if h.db == nil || req.Stream {
			return nil, status.Error(codes.InvalidArgument, "invalid task generation")
		}
		job, err := h.db.Task.Get(ctx, int(req.TaskID))
		if err != nil || job.PluginID != pluginID || job.UserID != int(req.UserID) || job.Status != "processing" || job.TaskType == "" {
			return nil, status.Error(codes.PermissionDenied, "inactive or unauthorized task")
		}
		var identity struct {
			Model string `json:"client_model"`
			Group int64  `json:"group_id"`
			Key   int64  `json:"api_key_id"`
		}
		data, err := json.Marshal(job.Input)
		if err != nil || json.Unmarshal(data, &identity) != nil || identity.Model != req.Model || identity.Group != req.GroupID || identity.Key != req.APIKeyID {
			return nil, status.Error(codes.PermissionDenied, "task identity mismatch")
		}
		operation = job.TaskType
		if name, ok := job.Attributes[taskOriginName].(string); ok && name != "" {
			originName = name
		}
	}
	var reply map[string]any
	var sent bool
	var sendErr error
	code, message := generate(ctx, HostGeneration{Plugin: pluginID, OriginName: originName, Operation: operation, TaskID: req.TaskID, APIKeyID: req.APIKeyID, UserID: req.UserID, GroupID: req.GroupID, Path: req.Path, Model: req.Model, Body: body, Stream: req.Stream}, func(headers http.Header, data []byte) error {
		if sendErr != nil {
			return sendErr
		}
		payload := map[string]any{}
		if !sent {
			payload["status_code"] = http.StatusOK
			payload["headers"] = httpHeadersToProtoHost(headers)
		}
		if stream == nil {
			if sent {
				return status.Error(codes.Internal, "duplicate generation document")
			}
			payload["body"] = string(data)
			reply = payload
		} else {
			payload["data"] = string(data)
			sendErr = stream.Send(&pb.HostStreamFrame{Event: "chunk", Status: "ok", Payload: mustHostPayload(payload)})
		}
		sent = true
		return sendErr
	})
	if sendErr != nil {
		return nil, sendErr
	}
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if code != 0 || !sent {
		kind := codes.Unavailable
		switch code {
		case 400, 404, 405, 413:
			kind = codes.InvalidArgument
		case 403:
			kind = codes.PermissionDenied
		case http.StatusPaymentRequired:
			kind = codes.FailedPrecondition
		case http.StatusTooManyRequests:
			kind = codes.ResourceExhausted
		}
		return nil, status.Error(kind, message)
	}
	if stream != nil {
		return nil, stream.Send(&pb.HostStreamFrame{Event: "done", Status: "ok", Done: true, Payload: []byte("{}")})
	}
	return reply, nil
}
