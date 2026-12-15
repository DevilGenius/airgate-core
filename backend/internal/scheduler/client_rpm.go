package scheduler

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"
)

const clientRPMCheck = `
local function allowClientRPM(key, totalMax, otherMax)
  local second=redis.call('TIME')[1]
  local minute=math.floor(tonumber(second)/60)
  local current=tonumber(redis.call('HGET',key,'minute') or '-1')
  local total=0
  local other=0
  if current==minute then
    total=tonumber(redis.call('HGET',key,'total') or '0')
    other=tonumber(redis.call('HGET',key,'other') or '0')
  end
  if totalMax>0 and total>=totalMax then return false end
  if otherMax>0 and other>=otherMax then return false end
  if totalMax>0 then total=total+1 end
  if otherMax>0 then other=other+1 end
  redis.call('HSET',key,'minute',minute,'total',total,'other',other)
  redis.call('EXPIRE',key,120)
  return true
end
`

var clientRPMScript = redis.NewScript(clientRPMCheck + `
return allowClientRPM(KEYS[1],tonumber(ARGV[1]),tonumber(ARGV[2])) and 1 or 0
`)

func clientRPMKey(keyID int) string { return fmt.Sprintf("ag:client:rpm:%d", keyID) }

func (s *Scheduler) AllowAPIKeyRPM(ctx context.Context, keyID, totalMax, otherMax int, countOther bool) (bool, error) {
	if s == nil || s.rdb == nil {
		return false, ErrSchedulingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, redisAdmissionTimeout)
	defer cancel()
	if !countOther {
		otherMax = 0
	}
	result, err := clientRPMScript.Run(ctx, s.rdb, []string{clientRPMKey(keyID)}, totalMax, otherMax).Int()
	if err != nil {
		return false, fmt.Errorf("%w: API Key RPM: %w", ErrSchedulingUnavailable, err)
	}
	return result == 1, nil
}
