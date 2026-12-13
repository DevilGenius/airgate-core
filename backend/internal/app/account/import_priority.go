package account

import (
	"errors"
	"fmt"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

type ImportGroupPool struct {
	GroupID int64  `json:"group_id"`
	Pool    string `json:"pool"`
}

// ImportGroupPriority applies only when the import creates a membership.
// An omitted group uses the membership default, not an account-wide value.
type ImportGroupPriority struct {
	GroupID   int64  `json:"group_id"`
	Mode      string `json:"mode"`
	Value     *int   `json:"value,omitempty"`
	Initial   *int   `json:"initial,omitempty"`
	Step      *int   `json:"step,omitempty"`
	GroupSize *int   `json:"group_size,omitempty"`
	Min       *int   `json:"min,omitempty"`
	Max       *int   `json:"max,omitempty"`
}

func ValidateImportMemberships(groups []int64, pools []ImportGroupPool, priorities []ImportGroupPriority) error {
	if len(pools) == 0 && len(priorities) == 0 {
		return nil
	}
	selected := make(map[int64]bool, len(groups))
	for _, id := range groups {
		selected[id] = id > 0
	}
	seen := make(map[int64]bool, len(pools))
	for _, p := range pools {
		if !selected[p.GroupID] || seen[p.GroupID] || !routingbundle.ValidPool(p.Pool) {
			return fmt.Errorf("group_pools 的分组 %d 必须已勾选且只能配置一次，池名必须合法", p.GroupID)
		}
		seen[p.GroupID] = true
	}
	clear(seen)
	for _, p := range priorities {
		if !selected[p.GroupID] || seen[p.GroupID] {
			return fmt.Errorf("group_priorities 的分组 %d 必须已勾选且只能配置一次", p.GroupID)
		}
		seen[p.GroupID] = true
		if err := p.validate(); err != nil {
			return fmt.Errorf("分组 %d: %w", p.GroupID, err)
		}
	}
	return nil
}

func (p ImportGroupPriority) bounds() (int, int) {
	low, high := -99999, 99999
	if p.Min != nil {
		low = *p.Min
	}
	if p.Max != nil {
		high = *p.Max
	}
	return low, high
}

func (p ImportGroupPriority) validate() error {
	switch p.Mode {
	case "fixed":
		if p.Value == nil || *p.Value < -99999 || *p.Value > 99999 || p.Initial != nil || p.Step != nil || p.GroupSize != nil || p.Min != nil || p.Max != nil {
			return errors.New("固定优先级只允许设置 -99999 到 99999 之间的 value")
		}
	case "sequence":
		low, high := p.bounds()
		if p.Value != nil || low < -99999 || high > 99999 || p.Initial == nil || *p.Initial < low || *p.Initial > high {
			return errors.New("优先级序列必须满足 -99999 ≤ min ≤ initial ≤ max ≤ 99999")
		}
		if p.Step == nil || *p.Step == 0 || p.GroupSize == nil || *p.GroupSize <= 0 {
			return errors.New("优先级序列的 step 不能为 0，group_size 必须为正整数")
		}
	default:
		return errors.New("优先级模式只能是 fixed 或 sequence")
	}
	return nil
}

// NextPriority fills gaps before advancing and keeps subsequent imports on the
// configured boundary when every reachable level is full.
func (p ImportGroupPriority) NextPriority(full map[int]bool) int {
	if p.Mode == "fixed" {
		return *p.Value
	}
	low, high := p.bounds()
	level := *p.Initial
	for full[level] {
		if *p.Step > high-level {
			return high
		}
		if *p.Step < low-level {
			return low
		}
		level += *p.Step
	}
	return level
}
