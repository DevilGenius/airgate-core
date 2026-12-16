package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrCapacityQueueFull    = errors.New("容量等待队列已满")
	ErrCapacityQueueTimeout = errors.New("等待上游容量超时")
)

// CapacityPoolKey identifies one independently scheduled capacity pool.
// Requests in different groups, platforms, or model families never block one
// another in the local bounded queue.
type CapacityPoolKey struct {
	GroupID  int
	Platform string
	Family   string
}

type capacityPoolScope struct {
	GroupID  int
	Platform string
}

func (k CapacityPoolKey) scope() capacityPoolScope {
	return capacityPoolScope{GroupID: k.GroupID, Platform: k.Platform}
}

func NewCapacityPoolKey(groupID int, platform, family string) CapacityPoolKey {
	return CapacityPoolKey{
		GroupID:  groupID,
		Platform: strings.ToLower(strings.TrimSpace(platform)),
		Family:   strings.ToLower(strings.TrimSpace(family)),
	}
}

// CapacityQueueStats is a lock-consistent snapshot of the bounded capacity
// queues plus monotonic lifecycle counters used by runtime monitoring.
type CapacityQueueStats struct {
	Waiters           int
	WaitingPools      int
	MaxPoolWaiters    int
	MaxWaitersPerPool int
	MaxTotalWaiters   int

	EnqueuedTotal      int64
	WokenTotal         int64
	TimedOutTotal      int64
	RejectedTotal      int64
	CanceledTotal      int64
	WaitCompletedTotal int64
	WaitDurationMS     int64
}

type capacityWaiterState uint8

const (
	capacityWaiterQueued capacityWaiterState = iota
	capacityWaiterWoken
	capacityWaiterTimedOut
	capacityWaiterCanceled
)

type capacityWaiter struct {
	keys     []CapacityPoolKey
	ready    chan struct{}
	queuedAt time.Time
	state    capacityWaiterState
}

type capacityPoolQueue struct {
	waiters []*capacityWaiter
}

// CapacityQueue is an in-process, pool-scoped, bounded FIFO wait queue. It
// replaces request-local polling: a released account slot wakes at most one
// waiter for the same scheduling pool.
type CapacityQueue struct {
	mu                sync.Mutex
	pools             map[CapacityPoolKey]*capacityPoolQueue
	generations       map[capacityPoolScope]uint64
	totalWaiters      int
	maxWaitersPerPool int
	maxTotalWaiters   int

	enqueuedTotal      atomic.Int64
	wokenTotal         atomic.Int64
	timedOutTotal      atomic.Int64
	rejectedTotal      atomic.Int64
	canceledTotal      atomic.Int64
	waitCompletedTotal atomic.Int64
	waitDurationNS     atomic.Int64
}

func NewCapacityQueue(maxWaitersPerPool, maxTotalWaiters int) *CapacityQueue {
	if maxWaitersPerPool <= 0 {
		maxWaitersPerPool = 1
	}
	if maxTotalWaiters < maxWaitersPerPool {
		maxTotalWaiters = maxWaitersPerPool
	}
	return &CapacityQueue{
		pools:             make(map[CapacityPoolKey]*capacityPoolQueue),
		generations:       make(map[capacityPoolScope]uint64),
		maxWaitersPerPool: maxWaitersPerPool,
		maxTotalWaiters:   maxTotalWaiters,
	}
}

// Wait enqueues one request and blocks until a slot release wakes it, the
// caller is canceled, or the bounded wait expires. Queue saturation rejects
// immediately and never creates another goroutine.
func (q *CapacityQueue) Wait(ctx context.Context, key CapacityPoolKey, timeout time.Duration, observedGeneration ...uint64) error {
	key = NewCapacityPoolKey(key.GroupID, key.Platform, key.Family)
	var gen uint64
	if len(observedGeneration) > 0 {
		gen = observedGeneration[0]
	}
	return q.wait(ctx, map[CapacityPoolKey]uint64{key: gen}, timeout, len(observedGeneration) > 0)
}

// WaitAny registers a single request in every saturated pool. A release in
// any of them removes all registrations under the same lock.
func (q *CapacityQueue) WaitAny(ctx context.Context, observed map[CapacityPoolKey]uint64, timeout time.Duration) error {
	return q.wait(ctx, observed, timeout, true)
}

func (q *CapacityQueue) wait(ctx context.Context, observed map[CapacityPoolKey]uint64, timeout time.Duration, checkGeneration bool) error {
	if q == nil || timeout <= 0 || len(observed) == 0 {
		return ErrCapacityQueueTimeout
	}
	if ctx == nil {
		ctx = context.Background()
	}
	waiter := &capacityWaiter{ready: make(chan struct{}), queuedAt: time.Now(), keys: make([]CapacityPoolKey, 0, len(observed))}
	q.mu.Lock()
	for key, gen := range observed {
		key = NewCapacityPoolKey(key.GroupID, key.Platform, key.Family)
		if checkGeneration && q.generations[key.scope()] != gen {
			q.mu.Unlock()
			return nil
		}
		if pool := q.pools[key]; pool == nil || len(pool.waiters) < q.maxWaitersPerPool {
			if !slices.Contains(waiter.keys, key) {
				waiter.keys = append(waiter.keys, key)
			}
		}
	}
	if q.totalWaiters >= q.maxTotalWaiters || len(waiter.keys) == 0 {
		q.mu.Unlock()
		q.rejectedTotal.Add(1)
		return ErrCapacityQueueFull
	}
	for _, key := range waiter.keys {
		pool := q.pools[key]
		if pool == nil {
			pool = &capacityPoolQueue{}
			q.pools[key] = pool
		}
		pool.waiters = append(pool.waiters, waiter)
	}
	q.totalWaiters++
	q.mu.Unlock()
	q.enqueuedTotal.Add(1)

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-waiter.ready:
		return nil
	case <-ctx.Done():
		if q.removeWaiter(waiter, capacityWaiterCanceled) {
			q.canceledTotal.Add(1)
			q.recordWaitCompletion(waiter)
			return ctx.Err()
		}
		// A slot notification won the race with cancellation.
		<-waiter.ready
		return nil
	case <-timer.C:
		if q.removeWaiter(waiter, capacityWaiterTimedOut) {
			q.timedOutTotal.Add(1)
			q.recordWaitCompletion(waiter)
			return ErrCapacityQueueTimeout
		}
		// A slot notification won the race with the timer.
		<-waiter.ready
		return nil
	}
}

// Notify wakes exactly one FIFO waiter for the pool. The caller invokes this
// after releasing an account slot; the woken request then performs a fresh
// scheduler selection and atomic slot acquisition.
func (q *CapacityQueue) Notify(key CapacityPoolKey) bool {
	if q == nil {
		return false
	}
	key = NewCapacityPoolKey(key.GroupID, key.Platform, key.Family)
	q.mu.Lock()
	q.generations[key.scope()]++
	pool := q.pools[key]
	if pool == nil || len(pool.waiters) == 0 {
		_, pool = q.oldestPoolWaiterLocked(key.scope())
		if pool == nil {
			q.mu.Unlock()
			return false
		}
	}
	waiter := pool.waiters[0]
	q.detachLocked(waiter, capacityWaiterWoken)
	close(waiter.ready)
	q.mu.Unlock()

	q.wokenTotal.Add(1)
	q.recordWaitCompletion(waiter)
	return true
}

func (q *CapacityQueue) oldestPoolWaiterLocked(scope capacityPoolScope) (CapacityPoolKey, *capacityPoolQueue) {
	var selectedKey CapacityPoolKey
	var selectedPool *capacityPoolQueue
	var selectedAt time.Time
	for key, pool := range q.pools {
		if key.scope() != scope || pool == nil || len(pool.waiters) == 0 || pool.waiters[0] == nil {
			continue
		}
		queuedAt := pool.waiters[0].queuedAt
		if selectedPool == nil || queuedAt.Before(selectedAt) {
			selectedKey = key
			selectedPool = pool
			selectedAt = queuedAt
		}
	}
	return selectedKey, selectedPool
}

// Generation returns the release edge observed before a caller probes the
// candidate accounts. Passing it to Wait closes the release-before-enqueue
// race without retaining stale wake signals for future requests.
func (q *CapacityQueue) Generation(key CapacityPoolKey) uint64 {
	if q == nil {
		return 0
	}
	key = NewCapacityPoolKey(key.GroupID, key.Platform, key.Family)
	q.mu.Lock()
	generation := q.generations[key.scope()]
	q.mu.Unlock()
	return generation
}

func (q *CapacityQueue) removeWaiter(waiter *capacityWaiter, state capacityWaiterState) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if waiter.state != capacityWaiterQueued {
		return false
	}
	q.detachLocked(waiter, state)
	return true
}

func (q *CapacityQueue) detachLocked(waiter *capacityWaiter, state capacityWaiterState) {
	waiter.state = state
	q.totalWaiters--
	for _, key := range waiter.keys {
		pool := q.pools[key]
		i := slices.Index(pool.waiters, waiter)
		pool.waiters = slices.Delete(pool.waiters, i, i+1)
		if len(pool.waiters) == 0 {
			delete(q.pools, key)
		}
	}
}

func (q *CapacityQueue) recordWaitCompletion(waiter *capacityWaiter) {
	if q == nil || waiter == nil {
		return
	}
	duration := time.Since(waiter.queuedAt)
	if duration < 0 {
		duration = 0
	}
	q.waitCompletedTotal.Add(1)
	q.waitDurationNS.Add(duration.Nanoseconds())
}

func (q *CapacityQueue) Stats() CapacityQueueStats {
	if q == nil {
		return CapacityQueueStats{}
	}
	q.mu.Lock()
	stats := CapacityQueueStats{
		Waiters:           q.totalWaiters,
		WaitingPools:      len(q.pools),
		MaxWaitersPerPool: q.maxWaitersPerPool,
		MaxTotalWaiters:   q.maxTotalWaiters,
	}
	for _, pool := range q.pools {
		if pool != nil && len(pool.waiters) > stats.MaxPoolWaiters {
			stats.MaxPoolWaiters = len(pool.waiters)
		}
	}
	q.mu.Unlock()

	stats.EnqueuedTotal = q.enqueuedTotal.Load()
	stats.WokenTotal = q.wokenTotal.Load()
	stats.TimedOutTotal = q.timedOutTotal.Load()
	stats.RejectedTotal = q.rejectedTotal.Load()
	stats.CanceledTotal = q.canceledTotal.Load()
	stats.WaitCompletedTotal = q.waitCompletedTotal.Load()
	stats.WaitDurationMS = q.waitDurationNS.Load() / int64(time.Millisecond)
	return stats
}
