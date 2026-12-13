package scheduler

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultLockTTL    = 6 * time.Minute // 需大于 HTTP 超时（5min），预留 1min 缓冲
	defaultMinDelay   = 200 * time.Millisecond
	defaultMaxDelay   = 2000 * time.Millisecond
	defaultBaseRPM    = 60
	jitterFactor      = 0.15 // ±15% 抖动
	waitPollFloor     = 100 * time.Millisecond
	waitPollCeil      = 1 * time.Second
	defaultMaxWaiters = 8
)

// MessageQueue 用户消息串行队列
// 通过分布式锁实现账户级请求串行化，配合 RPM 自适应延迟
type MessageQueue struct {
	rdb               *redis.Client
	rpm               *RPMCounter
	waiterRejectTotal atomic.Int64
}

// NewMessageQueue 创建消息队列
func NewMessageQueue(rdb *redis.Client, rpm *RPMCounter) *MessageQueue {
	return &MessageQueue{rdb: rdb, rpm: rpm}
}

// msgQueueLockKey 锁 key
func msgQueueLockKey(accountID int) string {
	return fmt.Sprintf("ag:queue:message:{%d}:lock", accountID)
}

// msgQueueLastKey 上次完成时间 key
func msgQueueLastKey(accountID int) string {
	return fmt.Sprintf("ag:queue:message:{%d}:last", accountID)
}

// acquireLockScript 可重入锁获取 Lua 脚本
var acquireLockScript = redis.NewScript(`
	local key = KEYS[1]
	local requestID = ARGV[1]
	local ttlMs = tonumber(ARGV[2])

	local current = redis.call('GET', key)
	if current == false then
		redis.call('SET', key, requestID, 'PX', ttlMs)
		return 1
	end
	if current == requestID then
		redis.call('PEXPIRE', key, ttlMs)
		return 1
	end
	return 0
`)

// releaseLockScript 释放锁并记录完成时间
var releaseLockScript = redis.NewScript(`
	local lockKey = KEYS[1]
	local lastKey = KEYS[2]
	local requestID = ARGV[1]

	local current = redis.call('GET', lockKey)
	if current == requestID then
		redis.call('DEL', lockKey)
		local now = redis.call('TIME')
		local nowMs = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
		redis.call('SET', lastKey, nowMs, 'EX', 60)
		return 1
	end
	return 0
`)

// waitersCounterKey 等待队列计数 key。
func waitersCounterKey(accountID int) string {
	return fmt.Sprintf("ag:queue:message:{%d}:waiters", accountID)
}

func waitersIndexKey() string {
	return "ag:queue:message:waiters"
}

var registerWaiterScript = redis.NewScript(`
	local key = KEYS[1]
	local indexKey = KEYS[2]
	local maxWaiters = tonumber(ARGV[1])
	local ttlMs = tonumber(ARGV[2])
	local accountID = ARGV[3]

	local current = tonumber(redis.call('GET', key) or '0')
	if current >= maxWaiters then
		if indexKey and accountID and current > 0 then
			redis.call('ZADD', indexKey, current, accountID)
		end
		return {0, current}
	end

	current = redis.call('INCR', key)
	if ttlMs > 0 then
		redis.call('PEXPIRE', key, ttlMs)
	end
	if indexKey and accountID then
		redis.call('ZADD', indexKey, current, accountID)
	end
	return {1, current}
`)

var releaseWaiterScript = redis.NewScript(`
	local key = KEYS[1]
	local indexKey = KEYS[2]
	local ttlMs = tonumber(ARGV[1])
	local accountID = ARGV[2]

	local current = tonumber(redis.call('GET', key) or '0')
	if current <= 1 then
		redis.call('DEL', key)
		if indexKey and accountID then
			redis.call('ZREM', indexKey, accountID)
		end
		return 1
	end

	current = redis.call('DECR', key)
	if ttlMs > 0 then
		redis.call('PEXPIRE', key, ttlMs)
	end
	if indexKey and accountID then
		redis.call('ZADD', indexKey, current, accountID)
	end
	return 1
`)

// MessageQueueStats exposes message-lock waiter counters for runtime sampling.
type MessageQueueStats struct {
	WaitersTotal      int
	MaxAccountWaiters int
	WaitingAccounts   int
	WaiterRejectTotal int64
}

// TryAcquire 尝试获取账户级消息锁
// 返回是否获取成功。如果获取失败，调用方应等待重试或放弃
func (m *MessageQueue) TryAcquire(ctx context.Context, accountID int, requestID string, lockTTL time.Duration) (bool, error) {
	if m.rdb == nil {
		return true, nil
	}
	ctx, cancel := context.WithTimeout(ctx, redisAdmissionTimeout)
	defer cancel()
	if lockTTL <= 0 {
		lockTTL = defaultLockTTL
	}

	key := msgQueueLockKey(accountID)
	result, err := acquireLockScript.Run(ctx, m.rdb, []string{key},
		requestID,
		lockTTL.Milliseconds(),
	).Int()

	if err != nil {
		return false, fmt.Errorf("%w: message lock: %w", ErrSchedulingUnavailable, err)
	}
	return result == 1, nil
}

// WaitAcquire 等待获取锁，最多等待 timeout 时间。
// maxWaiters 用于限制同一账号同时排队的请求数，防止 goroutine 堆积。
func (m *MessageQueue) WaitAcquire(ctx context.Context, accountID int, requestID string, lockTTL, timeout time.Duration, maxWaiters ...int) (bool, error) {
	if m.rdb == nil {
		return true, nil
	}
	if lockTTL <= 0 {
		lockTTL = defaultLockTTL
	}
	if timeout <= 0 {
		return m.TryAcquire(ctx, accountID, requestID, lockTTL)
	}

	deadline := time.Now().Add(timeout)
	poll := waitPollFloor
	waiterLimit := defaultMaxWaiters
	if len(maxWaiters) > 0 && maxWaiters[0] > 0 {
		waiterLimit = maxWaiters[0]
	}
	waiterKey := waitersCounterKey(accountID)
	waiterTTL := lockTTL + timeout + 60*time.Second
	waiterRegistered := false
	defer func() {
		if waiterRegistered {
			cleanup, cancel := context.WithTimeout(context.Background(), redisAdmissionTimeout)
			defer cancel()
			_, _ = releaseWaiterScript.Run(cleanup, m.rdb, []string{waiterKey, waitersIndexKey()}, waiterTTL.Milliseconds(), accountID).Result()
		}
	}()
	for {
		acquired, err := m.TryAcquire(ctx, accountID, requestID, lockTTL)
		if err != nil {
			return false, err
		}
		if acquired {
			return true, nil
		}

		if !waiterRegistered {
			raw, err := registerWaiterScript.Run(ctx, m.rdb, []string{waiterKey, waitersIndexKey()}, waiterLimit, waiterTTL.Milliseconds(), accountID).Result()
			if err != nil {
				return false, fmt.Errorf("%w: message wait: %w", ErrSchedulingUnavailable, err)
			}
			registered, _, ok := parseSlotScriptResult(raw)
			if !ok {
				return false, ErrSchedulingUnavailable
			}
			if registered != 1 {
				m.waiterRejectTotal.Add(1)
				return false, nil
			}
			waiterRegistered = true
		}

		// 检测孤立锁：TTL <= 0 表示 key 没有设置过期时间（orphaned）
		lockKey := msgQueueLockKey(accountID)
		ttl, err := m.rdb.TTL(ctx, lockKey).Result()
		if err == nil && ttl <= 0 {
			// ttl == -1 表示无过期时间，ttl == -2 表示 key 不存在
			// 仅在 key 存在但无过期时间时强制删除
			if ttl == -1 {
				m.rdb.Del(ctx, lockKey)
			}
		}

		if time.Now().After(deadline) {
			return false, nil
		}

		wait := poll
		if ttl > 0 && ttl < wait {
			wait = ttl
		}
		if remaining := time.Until(deadline); remaining < wait {
			wait = remaining
		}
		if wait <= 0 {
			return false, nil
		}

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return false, ctx.Err()
		case <-timer.C:
		}
		if poll < waitPollCeil {
			poll *= 2
			if poll > waitPollCeil {
				poll = waitPollCeil
			}
		}
	}
}

// Stats returns message-lock waiter counters without scanning Redis keyspace.
func (m *MessageQueue) Stats(ctx context.Context) MessageQueueStats {
	stats := MessageQueueStats{}
	if m == nil {
		return stats
	}
	stats.WaiterRejectTotal = m.waiterRejectTotal.Load()
	if m.rdb == nil {
		return stats
	}

	rows, err := m.rdb.ZRevRangeWithScores(ctx, waitersIndexKey(), 0, -1).Result()
	if err != nil || len(rows) == 0 {
		return stats
	}

	accountIDs := make([]int, 0, len(rows))
	keys := make([]string, 0, len(rows))
	staleMembers := make([]string, 0)
	for _, row := range rows {
		member := fmt.Sprint(row.Member)
		accountID, err := strconv.Atoi(member)
		if err != nil || accountID <= 0 {
			staleMembers = append(staleMembers, member)
			continue
		}
		accountIDs = append(accountIDs, accountID)
		keys = append(keys, waitersCounterKey(accountID))
	}
	if len(keys) == 0 {
		removeWaiterIndexMembers(ctx, m.rdb, staleMembers)
		return stats
	}

	values, err := m.rdb.MGet(ctx, keys...).Result()
	if err != nil {
		return stats
	}
	for index, value := range values {
		count, ok := redisIntValue(value)
		if !ok || count <= 0 {
			staleMembers = append(staleMembers, strconv.Itoa(accountIDs[index]))
			continue
		}
		stats.WaitingAccounts++
		stats.WaitersTotal += count
		if count > stats.MaxAccountWaiters {
			stats.MaxAccountWaiters = count
		}
	}
	removeWaiterIndexMembers(ctx, m.rdb, staleMembers)
	return stats
}

func removeWaiterIndexMembers(ctx context.Context, rdb *redis.Client, members []string) {
	if rdb == nil || len(members) == 0 {
		return
	}
	args := make([]interface{}, 0, len(members))
	for _, member := range members {
		if member == "" {
			continue
		}
		args = append(args, member)
	}
	if len(args) == 0 {
		return
	}
	_ = rdb.ZRem(ctx, waitersIndexKey(), args...).Err()
}

// ForceRelease 无条件删除账户的消息队列锁（用于管理员清理孤立锁）
func (m *MessageQueue) ForceRelease(ctx context.Context, accountID int) error {
	if m.rdb == nil {
		return nil
	}
	return m.rdb.Del(ctx, msgQueueLockKey(accountID)).Err()
}

// Release 释放锁并记录完成时间
func (m *MessageQueue) Release(ctx context.Context, accountID int, requestID string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), redisAdmissionTimeout)
	defer cancel()
	if m.rdb == nil {
		return nil
	}

	lockKey := msgQueueLockKey(accountID)
	lastKey := msgQueueLastKey(accountID)

	_, err := releaseLockScript.Run(ctx, m.rdb, []string{lockKey, lastKey},
		requestID,
	).Result()

	return err
}

// enforceDelayElapsedScript 使用 Redis 服务器时间计算距离上次完成的已过去时间（毫秒）
var enforceDelayElapsedScript = redis.NewScript(`
	local lastKey = KEYS[1]
	local lastMs = redis.call('GET', lastKey)
	if not lastMs then
		return -1
	end
	local now = redis.call('TIME')
	local nowMs = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
	return nowMs - tonumber(lastMs)
`)

// EnforceDelay 执行 RPM 自适应延迟
// 根据当前 RPM 使用率计算延迟时间，并等待
func (m *MessageQueue) EnforceDelay(ctx context.Context, accountID int, baseRPM int) error {
	delay := m.CalculateDelay(ctx, accountID, baseRPM)
	if delay <= 0 {
		return nil
	}

	// 使用 Redis 服务器时间计算距离上次完成的已过去时间
	lastKey := msgQueueLastKey(accountID)
	if m.rdb != nil {
		elapsedMs, err := enforceDelayElapsedScript.Run(ctx, m.rdb, []string{lastKey}).Int64()
		if err == nil && elapsedMs >= 0 {
			elapsed := time.Duration(elapsedMs) * time.Millisecond
			if elapsed >= delay {
				return nil // 已过去足够时间
			}
			delay -= elapsed
		}
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// CalculateDelay 计算 RPM 自适应延迟
func (m *MessageQueue) CalculateDelay(ctx context.Context, accountID int, baseRPM int) time.Duration {
	if baseRPM <= 0 {
		baseRPM = defaultBaseRPM
	}

	currentRPM, err := m.rpm.GetRPM(ctx, accountID)
	if err != nil {
		return defaultMinDelay
	}

	ratio := float64(currentRPM) / float64(baseRPM)

	var delay time.Duration
	switch {
	case ratio < 0.5:
		delay = defaultMinDelay
	case ratio < 0.8:
		// 线性插值 0.5~0.8 → minDelay~maxDelay
		t := (ratio - 0.5) / 0.3
		delayMs := float64(defaultMinDelay.Milliseconds()) + t*float64(defaultMaxDelay.Milliseconds()-defaultMinDelay.Milliseconds())
		delay = time.Duration(delayMs) * time.Millisecond
	default:
		delay = defaultMaxDelay
	}

	// ±15% 抖动
	jitter := 1.0 + (rand.Float64()*2-1)*jitterFactor
	delay = time.Duration(math.Round(float64(delay) * jitter))

	return delay
}

// IsRealUserMessage 判断请求是否为真实用户消息
// 真实用户消息：最后一条消息 role=user 且不包含 tool_result
func IsRealUserMessage(body []byte) bool {
	// 简单的 JSON 解析判断
	type message struct {
		Role    string      `json:"role"`
		Content interface{} `json:"content"`
	}
	var parsed struct {
		Messages []message `json:"messages"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return false
	}
	if len(parsed.Messages) == 0 {
		return false
	}

	last := parsed.Messages[len(parsed.Messages)-1]
	if last.Role != "user" {
		return false
	}

	// 检查 content 是否包含 tool_result 类型
	if contentList, ok := last.Content.([]interface{}); ok {
		for _, item := range contentList {
			if itemMap, ok := item.(map[string]interface{}); ok {
				if t, ok := itemMap["type"].(string); ok {
					if t == "tool_result" || t == "tool_use_result" {
						return false
					}
				}
			}
		}
	}

	return true
}
