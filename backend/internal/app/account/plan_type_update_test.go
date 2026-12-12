package account

import (
	"context"
	"fmt"
	"testing"
)

func TestManualCredentialReplacementCannotModifyPlan(t *testing.T) {
	for _, plan := range []string{"team", ""} {
		var captured UpdateInput
		service := NewService(stubRepository{
			findByID: func(context.Context, int, LoadOptions) (Account, error) {
				return Account{ID: 1, Credentials: map[string]string{"access_token": "secret", "plan_type": "plus"}, Extra: map[string]any{"plan_type_locked": true}}, nil
			},
			update: func(_ context.Context, _ int, input UpdateInput) (Account, error) {
				captured = input
				return Account{ID: 1, Credentials: input.Credentials}, nil
			},
		}, nil, nil, nil)
		if _, err := service.Update(t.Context(), 1, UpdateInput{Credentials: map[string]string{"access_token": "new", "plan_type": plan}}); err != nil {
			t.Fatal(err)
		}
		if captured.AutomaticCredentials || captured.Credentials["plan_type"] != "plus" || captured.Credentials["access_token"] != "new" || captured.HasExtra {
			t.Fatalf("manual patch: %+v", captured)
		}
	}
}

func TestBulkUpdatePreservesCredentialsAndExtra(t *testing.T) {
	pool := false
	patches := map[int]UpdateInput{}
	service := NewService(stubRepository{
		findByID: func(_ context.Context, id int, _ LoadOptions) (Account, error) {
			return Account{ID: id, Credentials: map[string]string{"access_token": fmt.Sprint(id)}, Extra: map[string]any{"keep": id, "plan_type_locked": true}}, nil
		},
		update: func(_ context.Context, id int, input UpdateInput) (Account, error) {
			patches[id] = input
			return Account{ID: id}, nil
		},
		listAll: func(context.Context, ListFilter) ([]Account, error) { return nil, nil },
	}, nil, nil, nil)
	result := service.BulkUpdate(t.Context(), BulkUpdateInput{IDs: []int{1, 2}, UpstreamIsPool: &pool, Extra: map[string]any{"msg_lock_enabled": true}, HasExtra: true})
	if result.Success != 2 || len(patches) != 2 {
		t.Fatalf("bulk update: %+v", result)
	}
	for id, patch := range patches {
		if patch.Credentials != nil || patch.Extra["keep"] != id || patch.Extra["plan_type_locked"] != nil || patch.Extra["msg_lock_enabled"] != true || patch.UpstreamIsPool == nil || *patch.UpstreamIsPool {
			t.Fatalf("patch %d: %+v", id, patch)
		}
	}
}
