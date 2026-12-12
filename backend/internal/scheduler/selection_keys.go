package scheduler

import (
	"hash/maphash"
	"slices"
	"sync/atomic"
)

// Cache only the invariant part of a Redis MGET, never a command, its context,
// or its result. Bounded independently of group count and incoming model names.
type selectionKeyCache [32]atomic.Pointer[selectionKeys]

type selectionKeys struct {
	ids    []int
	family string
	args   []any
}

var selectionSeed = maphash.MakeSeed()

// ids is a non-empty, request-owned slice. Compare the entire ordered list on
// hit; neither a hash collision nor a membership change can redirect a lookup.
func (c *selectionKeyCache) args(ids []int, family string) []any {
	var slot *atomic.Pointer[selectionKeys]
	if cap(ids) <= 1024 && len(family) <= 256 {
		h := maphash.String(selectionSeed, family) ^ uint64(ids[0]) ^ uint64(len(ids))
		slot = &c[h%uint64(len(c))]
		if prev := slot.Load(); prev != nil && prev.family == family && slices.Equal(prev.ids, ids) {
			return slices.Clone(prev.args)
		}
	}
	args := loadArgs(ids)
	for _, id := range ids {
		args = append(args, familyCooldownReasonKey(id, family))
	}
	if slot != nil {
		// Commands and Redis hooks may mutate their own argument slice.
		slot.Store(&selectionKeys{ids: ids, family: family, args: slices.Clone(args)})
	}
	return args
}

func loadArgs(ids []int) []any {
	args := make([]any, 1, 1+2*len(ids))
	args[0] = "mget"
	for _, id := range ids {
		args = append(args, concurrencyCountKey(id))
	}
	return args
}
