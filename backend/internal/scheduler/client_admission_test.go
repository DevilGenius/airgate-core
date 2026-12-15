package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// Count client/server exchanges, not the Redis calls inside Lua. A cold
// EVALSHA followed by EVAL counts twice. Benchmarks warm the scripts first.
type admissionCalls struct {
	count atomic.Int64
	mock  bool
}

func (h *admissionCalls) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *admissionCalls) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *admissionCalls) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.count.Add(1)
		if h.mock {
			cmd.(*redis.Cmd).SetVal(int64(1))
			return nil
		}
		return next(ctx, cmd)
	}
}

func TestClientAdmissionRoundTrips(t *testing.T) {
	for _, tc := range []struct {
		name   string
		limits ClientLimits
		want   int64
	}{
		{"none", ClientLimits{UserID: 1, KeyID: 2, CountNonResponses: true}, 0},
		{"responses-exempt", ClientLimits{KeyID: 2, NonResponsesRPM: 1}, 0},
		{"non-responses", ClientLimits{KeyID: 2, NonResponsesRPM: 1, CountNonResponses: true}, 1},
		{"rpm-only", ClientLimits{KeyID: 2, TotalRPM: 5}, 1},
		{"host", ClientLimits{UserID: 1, UserConcurrency: 1}, 2},
		{"key-only", ClientLimits{KeyID: 2, KeyConcurrency: 1}, 2},
		{"all", ClientLimits{UserID: 1, KeyID: 2, UserConcurrency: 2, KeyConcurrency: 1, TotalRPM: 5, NonResponsesRPM: 3, CountNonResponses: true}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
			defer func() { _ = rdb.Close() }()
			calls := &admissionCalls{mock: true}
			rdb.AddHook(calls)
			ctx, release, err := NewConcurrencyManager(rdb).AdmitClient(t.Context(), tc.limits)
			if err != nil {
				t.Fatal(err)
			}
			release()
			if got := calls.count.Load(); got != tc.want {
				t.Fatalf("Redis operations = %d, want %d", got, tc.want)
			}
			if tc.want < 2 && ctx != t.Context() {
				t.Fatal("created lease context without a slot")
			}
		})
	}
}

func isolatedClientID(t testing.TB, rdb *redis.Client) int {
	t.Helper()
	id := -int(time.Now().UnixNano()) // Never touch a real user's or API key's quota.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := rdb.Del(ctx, clientRPMKey(id), userConcurrencyKey(id), userConcurrencyCountKey(id), userConcurrencyKey(id)+":leases", apiKeyConcurrencyKey(id), apiKeyConcurrencyCountKey(id), apiKeyConcurrencyKey(id)+":leases").Err(); err != nil {
			t.Error(err)
		}
	})
	return id
}

func TestLocalCombinedClientAdmission(t *testing.T) {
	rdb := localReviewRedis(t)
	a, b := NewConcurrencyManager(rdb), NewConcurrencyManager(localReviewRedis(t))
	id := isolatedClientID(t, rdb)
	ctx := t.Context()
	limits := ClientLimits{UserID: id, KeyID: id, UserConcurrency: 2, KeyConcurrency: 1, TotalRPM: 4, NonResponsesRPM: 1, CountNonResponses: true}
	now, err := rdb.Time(ctx).Result()
	if err != nil {
		t.Fatal(err)
	}
	if now.Second() >= 59 {
		t.Skip("avoid crossing a real Redis minute boundary")
	}
	parent, cancel := context.WithCancel(ctx)
	defer cancel()
	_, release, err := a.AdmitClient(parent, limits)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(release)
	defer release()
	deny := func(want error) {
		t.Helper()
		_, done, err := b.AdmitClient(ctx, limits)
		if done != nil {
			done()
		}
		if !errors.Is(err, want) {
			t.Fatalf("admission = %v, want %v", err, want)
		}
	}
	deny(ErrClientRPM)
	limits.CountNonResponses = false
	deny(ErrConcurrencyLimit) // Key full: no partial user acquisition.
	limits.UserConcurrency, limits.KeyConcurrency = 1, 2
	deny(ErrConcurrencyLimit) // User full: no partial key acquisition.
	if b.RejectTotal() != 2 {
		t.Fatalf("unexpected concurrency rejections: %d", b.RejectTotal())
	}
	for _, key := range []string{userConcurrencyKey(id), apiKeyConcurrencyKey(id)} {
		if n, err := rdb.ZCard(ctx, key).Result(); err != nil || n != 1 {
			t.Fatalf("partial reservation: %d %v", n, err)
		}
	}
	cancel()
	release() // Cleanup must work even though the request was canceled.
	_, done, err := b.AdmitClient(ctx, limits)
	if err != nil {
		t.Fatal(err)
	}
	done()
	deny(ErrClientRPM) // The two concurrency rejections consumed RPM too.
	for _, key := range []string{userConcurrencyKey(id), apiKeyConcurrencyKey(id)} {
		if n, err := rdb.Exists(ctx, key, key+":leases").Result(); err != nil || n != 0 {
			t.Fatalf("leaked slot: %d %v", n, err)
		}
	}
}

func TestLocalClientRenewalRequiresBothLeases(t *testing.T) {
	rdb := localReviewRedis(t)
	id := isolatedClientID(t, rdb)
	ctx := t.Context()
	cm := NewConcurrencyManager(rdb)
	_, release, err := cm.AdmitClient(ctx, ClientLimits{UserID: id, KeyID: id, UserConcurrency: 1, KeyConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	user, key := userConcurrencyKey(id), apiKeyConcurrencyKey(id)
	keys := []string{user, userConcurrencyCountKey(id), key, apiKeyConcurrencyCountKey(id)}
	tokens, err := rdb.ZRange(ctx, user, 0, -1).Result()
	if err != nil || len(tokens) != 1 {
		t.Fatalf("lease tokens: %v %v", tokens, err)
	}
	token := tokens[0]
	renew := func(want int) {
		t.Helper()
		if got, err := renewSlotScript.Run(ctx, rdb, keys, token, 300).Int(); err != nil || got != want {
			t.Fatalf("renewal = %d %v, want %d", got, err, want)
		}
	}
	renew(1)
	before, err := rdb.ZScore(ctx, user+":leases", token).Result()
	if err != nil {
		t.Fatal(err)
	}
	cm.ReleaseAPIKeySlot(ctx, id, token)
	renew(0)
	if after, err := rdb.ZScore(ctx, user+":leases", token).Result(); err != nil || after != before {
		t.Fatalf("partially renewed user lease: %v -> %v, %v", before, after, err)
	}
	if n, err := rdb.ZCard(ctx, key).Result(); err != nil || n != 0 {
		t.Fatalf("revived lost key lease: %d %v", n, err)
	}
}

// Compare the previous native request's serial Redis calls with AdmitClient.
// Only admission + release are timed; no account, request or ledger is created.
func BenchmarkLocalClientAdmission(b *testing.B) {
	for _, tc := range []struct {
		name string
		max  int
	}{{"no-rules", 0}, {"all-rules", 1_000_000}} {
		for _, mode := range []string{"serial", "combined"} {
			b.Run(tc.name+"/"+mode, func(b *testing.B) {
				rdb := localReviewRedis(b)
				id := isolatedClientID(b, rdb)
				calls := new(admissionCalls)
				rdb.AddHook(calls)
				cm, s := NewConcurrencyManager(rdb), NewScheduler(nil, rdb)
				ctx := b.Context()
				limits := ClientLimits{UserID: id, KeyID: id, UserConcurrency: tc.max, KeyConcurrency: tc.max, TotalRPM: tc.max, NonResponsesRPM: tc.max, CountNonResponses: true}
				run := func() {
					if mode == "combined" {
						_, done, err := cm.AdmitClient(ctx, limits)
						if err != nil {
							b.Fatal(err)
						}
						done()
						return
					}
					if ok, err := s.AllowAPIKeyRPM(ctx, id, tc.max, tc.max, true); err != nil || !ok {
						b.Fatalf("RPM: %v %v", ok, err)
					}
					token := rand.Text()
					if err := cm.AcquireUserSlot(ctx, id, token, tc.max, defaultSlotTTL); err != nil {
						b.Fatal(err)
					}
					if err := cm.AcquireAPIKeySlot(ctx, id, token, tc.max, defaultSlotTTL); err != nil {
						b.Fatal(err)
					}
					cm.ReleaseAPIKeySlot(ctx, id, token)
					cm.ReleaseUserSlot(ctx, id, token)
				}
				run()
				calls.count.Store(0)
				for b.Loop() {
					run()
				}
				b.ReportMetric(float64(calls.count.Load())/float64(b.N), "redis/op")
			})
		}
	}
}
