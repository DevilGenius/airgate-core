package attempt

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type retentionStore struct {
	JournalStore
	calls []time.Time
}

func (s *retentionStore) PruneExpired(ctx context.Context, limit int) (PruneResult, error) {
	s.calls = append(s.calls, time.Now())
	switch len(s.calls) {
	case 1:
		return PruneResult{Deferred: limit}, nil
	case 2:
		return PruneResult{}, errors.New("database unavailable")
	default:
		<-ctx.Done()
		return PruneResult{}, ctx.Err()
	}
}

func TestRetentionYieldsBacksOffAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := &retentionStore{}
		done := make(chan struct{})
		go func() {
			defer close(done)
			DurableJournal{Store: store}.RunRetention(ctx)
		}()
		synctest.Wait()
		if len(store.calls) != 1 {
			t.Fatal("expected immediate first batch", store.calls)
		}
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if len(store.calls) != 2 {
			t.Fatal("backlog did not resume", store.calls)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(store.calls) != 3 {
			t.Fatal("failed batch should back off", store.calls)
		}
		time.Sleep(65 * time.Second)
		synctest.Wait()
		if len(store.calls) != 4 {
			t.Fatal("blocked batch did not time out", store.calls)
		}
		cancel()
		<-done
	})
}
