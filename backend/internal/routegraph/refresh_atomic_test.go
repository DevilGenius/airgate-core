package routegraph

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/ent"
)

// Force the precise ordering that used to let a late account read restore a
// credential removed while its query was in flight.
func TestLateRefreshCannotRestoreRevokedCredential(t *testing.T) {
	a := &ent.Account{ID: 7, Type: "apikey", Platform: "openai"}
	g := &ent.Group{ID: 1, Edges: ent.GroupEdges{Accounts: []*ent.Account{a}}}
	t.Cleanup(SetSnapshotForTesting([]*ent.Group{g}))
	before := Current()
	started, release := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	finished := make(chan error, 1)
	reads := 0
	go func() {
		finished <- refreshSnapshot(ctx, func(base *Snapshot) (*Snapshot, error) {
			reads++
			next := cloneSnapshot(base)
			if reads == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return next, nil
		})
	}()
	<-started
	RemoveAccount(7)
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if reads != 2 || Group(1).CredentialAccount(7, "openai", "apikey", "default", "m") != nil {
		t.Fatal("late read restored revoked membership", reads)
	}
	if before.groupsByID[1].CredentialAccount(7, "openai", "apikey", "default", "m").Account != a {
		t.Fatal("prior snapshot was mutated")
	}
}

func TestCanceledGraphLoadCannotInstall(t *testing.T) {
	t.Cleanup(preserveSnapshot(t))
	before := Current()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := refreshSnapshot(ctx, func(*Snapshot) (*Snapshot, error) {
		cancel()
		return newEmptySnapshot(), nil
	})
	if !errors.Is(err, context.Canceled) || Current() != before {
		t.Fatal("installed a canceled refresh", err)
	}
}
