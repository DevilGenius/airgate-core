package plugin

import (
	"context"
	"errors"

	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqljson"

	"github.com/DevilGenius/airgate-core/ent/account"
	"github.com/DevilGenius/airgate-core/internal/routegraph"
)

func (h *HostService) persistCredentials(ctx context.Context, platform string, payload []byte) (map[string]interface{}, error) {
	if h.db == nil || h.manager == nil {
		return nil, errors.New("credential repository unavailable")
	}
	h.manager.mu.RLock()
	instance := h.manager.instances[platform]
	if instance != nil {
		platform = instance.Platform
	}
	h.manager.mu.RUnlock()
	if instance == nil || platform == "" {
		return nil, errors.New("credential platform unavailable")
	}
	var req struct {
		AccountID int               `json:"account_id"`
		Previous  map[string]string `json:"previous"`
		Next      map[string]string `json:"next"`
	}
	if err := decodeHostPayload(payload, &req); err != nil {
		return nil, err
	}
	if req.AccountID <= 0 || len(req.Previous) == 0 || len(req.Next) == 0 || len(payload) > 128<<10 {
		return nil, errors.New("invalid credential update")
	}
	n, err := h.db.Account.Update().Where(account.ID(req.AccountID), account.PlatformEQ(platform), func(s *sql.Selector) { s.Where(sqljson.ValueEQ(account.FieldCredentials, req.Previous)) }).SetCredentials(req.Next).Save(ctx)
	if err != nil {
		return nil, err
	}
	if n == 1 {
		if err := routegraph.RefreshAccount(ctx, h.db, req.AccountID); err != nil {
			return nil, err
		}
	}
	return map[string]interface{}{"updated": n == 1}, nil
}
