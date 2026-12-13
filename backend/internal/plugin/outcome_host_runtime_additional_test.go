package plugin

import (
	"context"

	"net/http"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect/sql/schema"

	"github.com/DevilGenius/airgate-core/ent"
	entaccount "github.com/DevilGenius/airgate-core/ent/account"

	"github.com/DevilGenius/airgate-core/internal/scheduler"
	"github.com/DevilGenius/airgate-core/internal/testdb"
	sdk "github.com/DevilGenius/airgate-sdk/sdkgo"
)

func TestHostServiceOutcomeAndCapacityBranchesWithSQLite(t *testing.T) {
	ctx := context.Background()
	db := testdb.OpenMemoryEnt(t, "plugin_host_outcome_capacity", schema.WithGlobalUniqueID(false))
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("close db: %v", err)
		}
	}()

	accountEnt, err := db.Account.Create().
		SetName("host-capacity").
		SetPlatform("openai").
		SetType("apikey").
		SetMaxConcurrency(2).
		Save(ctx)
	if err != nil {
		t.Fatalf("create account: %v", err)
	}

	var nilHost *HostService
	release, ok := nilHost.acquireHostForwardAccountCapacity(ctx, accountEnt)
	if !ok || release == nil {
		t.Fatalf("nil host capacity ok=%v releaseNil=%v", ok, release == nil)
	}
	release()

	host := &HostService{
		scheduler:   scheduler.NewScheduler(db, nil),
		concurrency: scheduler.NewConcurrencyManager(nil),
	}
	release, ok = host.acquireHostForwardAccountCapacity(ctx, accountEnt)
	if !ok || release == nil {
		t.Fatalf("host capacity ok=%v releaseNil=%v", ok, release == nil)
	}
	release()
	if got := hostForwardMaxConcurrency(&ent.Account{MaxConcurrency: 0}); got != scheduler.DefaultAccountMaxConcurrency {
		t.Fatalf("default host max concurrency = %d", got)
	}
	if got := hostForwardMaxConcurrency(accountEnt); got != 2 {
		t.Fatalf("host max concurrency = %d, want 2", got)
	}

	host.applyHostOutcome(ctx, accountEnt.ID, accountEnt, "gpt-4.1", sdk.ForwardOutcome{
		Kind:     sdk.OutcomeAccountDead,
		Reason:   "invalid credentials",
		Upstream: sdk.UpstreamResponse{StatusCode: http.StatusUnauthorized},
	}, 25*time.Millisecond)
	updated, err := db.Account.Get(ctx, accountEnt.ID)
	if err != nil {
		t.Fatalf("get updated account: %v", err)
	}
	if updated.State != entaccount.StateDisabled || !strings.Contains(updated.ErrorMsg, "[gpt-4.1] invalid credentials") {
		t.Fatalf("updated account state=%s error=%q", updated.State, updated.ErrorMsg)
	}
}
