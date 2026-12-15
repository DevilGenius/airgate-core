package scheduler

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9"
)

var ErrClientRPM = errors.New("API key RPM limit reached")

// ClientLimits describes the authenticated principal, not an upstream account.
// Host dispatches without a key still share the user's concurrency budget.
type ClientLimits struct {
	UserID, KeyID                   int
	UserConcurrency, KeyConcurrency int
	TotalRPM, NonResponsesRPM       int
	CountNonResponses               bool
}

// KEYS: one (slot, count) pair per lease, then the optional RPM key.
// ARGV: total RPM, other RPM, token, TTL, then one maximum per pair.
// As before, RPM is consumed even when concurrency rejects the request.
// Check both capacities before granting either slot, so no rollback is needed.
var admitClientScript = redis.NewScript(slotLeaseHelpers + clientRPMCheck + `
local total,other=tonumber(ARGV[1]),tonumber(ARGV[2])
if total>0 or other>0 then
  if not allowClientRPM(KEYS[#KEYS],total,other) then return -1 end
end
local n=#ARGV-4
if n==0 then return 1 end
local token,ttl,now=ARGV[3],tonumber(ARGV[4]),leaseNow()
for i=1,n do
  local key=KEYS[2*i-1]
  local removed=cleanSlotLeases(key,now,ttl)
  local current=redis.call('ZCARD',key)
  if removed>0 then refreshSlotLeaseKeys(key,KEYS[2*i],now,current) end
  if current>=tonumber(ARGV[4+i]) then return 0 end
end
for i=1,n do
  local key=KEYS[2*i-1]
  redis.call('ZADD',key,now,token)
  redis.call('ZADD',key..':leases',now+ttl,token)
  refreshSlotLeaseKeys(key,KEYS[2*i],now,redis.call('ZCARD',key))
end
return 1
`)

var releaseClientScript = redis.NewScript(slotLeaseHelpers + releaseSlotHelper + `
for i=1,#KEYS,2 do releaseSlot(KEYS[i],KEYS[i+1]) end
return 1
`)

// AdmitClient batches the applicable rules in one Redis operation. Only actual
// leases need a renewal worker and a matching release, even on cancellation.
func (cm *ConcurrencyManager) AdmitClient(ctx context.Context, limits ClientLimits) (context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	if !cm.Distributed() {
		return ctx, nil, ErrSchedulingUnavailable
	}
	if limits.KeyID == 0 {
		limits.TotalRPM, limits.NonResponsesRPM, limits.KeyConcurrency = 0, 0, 0
	}
	if !limits.CountNonResponses {
		limits.NonResponsesRPM = 0
	}
	var keys []string
	var maxima []any
	if limits.UserConcurrency > 0 {
		keys = append(keys, userConcurrencyKey(limits.UserID), userConcurrencyCountKey(limits.UserID))
		maxima = append(maxima, limits.UserConcurrency)
	}
	if limits.KeyConcurrency > 0 {
		keys = append(keys, apiKeyConcurrencyKey(limits.KeyID), apiKeyConcurrencyCountKey(limits.KeyID))
		maxima = append(maxima, limits.KeyConcurrency)
	}
	slots := keys
	if limits.TotalRPM > 0 || limits.NonResponsesRPM > 0 {
		keys = append(keys, clientRPMKey(limits.KeyID))
	}
	if len(keys) == 0 {
		return ctx, func() {}, nil
	}
	// A task replay can share a journal ID, but never a lease token.
	var token string
	if len(slots) > 0 {
		token = rand.Text()
	}
	ttl := int(defaultSlotTTL.Seconds())
	args := append([]any{limits.TotalRPM, limits.NonResponsesRPM, token, ttl}, maxima...)
	admission, cancel := context.WithTimeout(ctx, redisAdmissionTimeout)
	result, err := admitClientScript.Run(admission, cm.rdb, keys, args...).Int()
	cancel()
	release := func() {
		cleanup, stop := context.WithTimeout(context.Background(), redisAdmissionTimeout)
		defer stop()
		_ = releaseClientScript.Run(cleanup, cm.rdb, slots, token, ttl, int(concurrencyZeroCountTTL.Seconds())).Err()
	}
	if err != nil {
		// The command may have committed before the connection was lost.
		if len(slots) > 0 {
			release()
		}
		return ctx, nil, fmt.Errorf("%w: client admission: %w", ErrSchedulingUnavailable, err)
	}
	switch result {
	case -1:
		return ctx, nil, ErrClientRPM
	case 0:
		cm.rejectTotal.Add(1)
		return ctx, nil, ErrConcurrencyLimit
	case 1:
	default:
		return ctx, nil, ErrSchedulingUnavailable
	}
	if len(slots) == 0 {
		return ctx, func() {}, nil
	}
	lease, stop := MaintainLease(ctx, defaultSlotTTL, func(ctx context.Context) (bool, error) {
		owned, err := renewSlotScript.Run(ctx, cm.rdb, slots, token, ttl).Int()
		return owned == 1, err
	})
	return lease, func() { stop(); release() }, nil
}
