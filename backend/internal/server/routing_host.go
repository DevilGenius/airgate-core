package server

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/DevilGenius/airgate-core/ent/apikey"

	"github.com/DevilGenius/airgate-core/internal/auth"
	"github.com/DevilGenius/airgate-core/internal/plugin"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

type hostWriter struct {
	header  http.Header
	emit    func(http.Header, []byte) error
	written bool
}

func (w *hostWriter) Header() http.Header { return w.header }
func (w *hostWriter) Written() bool       { return w.written }
func (w *hostWriter) Flush()              {}
func (w *hostWriter) WriteHeader(int)     {}
func (w *hostWriter) Write(p []byte) (int, error) {
	w.written = true
	if err := w.emit(w.header, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *Server) generateForHost(ctx context.Context, req plugin.HostGeneration, emit func(http.Header, []byte) error) (int, string) {
	if s.routingRuntime == nil || s.routingCatalog == nil {
		return 503, "routing runtime unavailable"
	}
	user := routegraph.User(int(req.UserID))
	if !user.Active() {
		return 403, "inactive user"
	}
	info := &auth.APIKeyInfo{UserID: user.ID, UserEmail: user.Email, UserBalance: user.Balance, UserMaxConcurrency: user.MaxConcurrency, SellRate: 1}
	principal := req.Plugin
	if req.APIKeyID > 0 {
		if req.TaskID <= 0 || req.GroupID <= 0 || s.db == nil {
			return 403, "task key requires a bound group"
		}
		key, err := s.db.APIKey.Query().Where(apikey.ID(int(req.APIKeyID)), apikey.StatusEQ(apikey.StatusActive)).WithGroup().WithUser().Only(ctx)
		if err != nil || key.Edges.User == nil || key.Edges.User.ID != user.ID || key.Edges.Group == nil || key.Edges.Group.ID != int(req.GroupID) || key.ExpiresAt != nil && !key.ExpiresAt.After(time.Now()) || key.QuotaUsd > 0 && key.UsedQuota >= key.QuotaUsd {
			return 403, "invalid task key"
		}
		info.KeyID, info.SellRate = key.ID, key.SellRate
		info.KeyMaxConcurrency, info.KeyMaxRPM, info.KeyMaxNonResponsesRPM = key.MaxConcurrency, key.MaxRpm, key.MaxNonResponsesRpm
		principal = ""
	}
	groupID, snapshot, err := s.routingRuntime.CaptureRequest(req.GroupID, req.Path, req.Model, func(id int64) (int, bool) {
		group := routegraph.Group(int(id))
		if group == nil {
			return 0, false
		}
		_, ok := group.AllowedUsers[user.ID]
		return group.SortWeight, !group.IsExclusive || ok
	})
	if err != nil {
		return 403, "no authorized routing bundle for request"
	}
	iface, ok := snapshot.NativeHTTP(req.Path)
	if !ok || string(iface.Operation) != req.Operation {
		return 400, "unsupported generation interface"
	}
	info.GroupID = int(groupID)
	var requestID string
	if req.TaskID > 0 {
		requestID = "task:" + strconv.FormatInt(req.TaskID, 10)
	}
	writer := &hostWriter{header: make(http.Header), emit: emit}
	return s.executeNative(ctx, nativeCall{info: info, snapshot: snapshot, iface: iface, path: req.Path, writer: writer, plugin: principal, requestID: requestID, expectedModel: req.Model, expectedStream: &req.Stream}, req.Body)
}
