package routingbundle

import "errors"

const (
	minPriority = -99999
	maxPriority = 99999
)

// MemberPriorityBatch uses request order for sequence assignment, never lock order.
type MemberPriorityBatch struct {
	AccountIDs []int64           `json:"account_ids"`
	Pool       *string           `json:"pool,omitempty"`
	Priority   *int              `json:"priority"`
	Offset     *int              `json:"priority_offset"`
	Sequence   *PrioritySequence `json:"priority_sequence"`
}

type PrioritySequence struct {
	Initial   *int `json:"initial"`
	Step      int  `json:"step"`
	GroupSize int  `json:"group_size"`
}

func (b MemberPriorityBatch) Validate(group int64) error {
	if err := validateMemberIDs(group, b.AccountIDs); err != nil {
		return err
	}
	if b.Pool != nil && !ValidPool(*b.Pool) {
		return &DraftError{errors.New("invalid pool key")}
	}
	modes := 0
	if b.Priority != nil {
		modes++
		if *b.Priority < minPriority || *b.Priority > maxPriority {
			return &DraftError{errors.New("priority outside supported range")}
		}
	}
	if b.Offset != nil {
		modes++
		if *b.Offset == 0 || *b.Offset < minPriority-maxPriority || *b.Offset > maxPriority-minPriority {
			return &DraftError{errors.New("invalid priority offset")}
		}
	}
	if s := b.Sequence; s != nil {
		modes++
		if s.Initial == nil || *s.Initial < minPriority || *s.Initial > maxPriority || s.Step == 0 || s.GroupSize < 1 {
			return &DraftError{errors.New("invalid priority sequence")}
		}
	}
	if modes != 1 {
		return &DraftError{errors.New("select exactly one priority operation")}
	}
	return nil
}

// Changes consumes the occupancy counts of unselected members of this group.
func (b MemberPriorityBatch) Changes(current map[int64]int, occupied map[int]int) ([]MemberChange, error) {
	changes := make([]MemberChange, len(b.AccountIDs))
	level, clamped := 0, false
	if b.Sequence != nil {
		level = *b.Sequence.Initial
	}
	for i, id := range b.AccountIDs {
		value := current[id]
		switch {
		case b.Priority != nil:
			value = *b.Priority
		case b.Offset != nil:
			value += *b.Offset
			if value < minPriority || value > maxPriority {
				return nil, &DraftError{errors.New("priority offset exceeds -99999 to 99999")}
			}
		case b.Sequence != nil:
			s := b.Sequence
			for !clamped && occupied[level] >= s.GroupSize {
				if s.Step < minPriority-level || s.Step > maxPriority-level {
					// Only a pre-filled level may force the sequence onto the boundary.
					if i > 0 && level == *changes[i-1].Priority {
						return nil, &DraftError{errors.New("priority sequence exceeds -99999 to 99999")}
					}
					level, clamped = maxPriority, true
					if s.Step < 0 {
						level = minPriority
					}
					break
				}
				level += s.Step
			}
			occupied[level]++
			value = level
		}
		changes[i] = MemberChange{AccountID: id, Pool: b.Pool, Priority: &value}
	}
	return changes, nil
}
