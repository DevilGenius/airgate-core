package routingbundle

import (
	"math"
	"testing"
)

func TestMemberPriorityBatch(t *testing.T) {
	zero, minus, initial := 0, -20, 1000
	current := map[int64]int{9: 20, 5: 0, 4: -6, 3: 42}
	for _, tt := range []struct {
		batch MemberPriorityBatch
		want  []int
	}{
		{MemberPriorityBatch{Priority: &zero}, []int{0, 0, 0, 0}},
		{MemberPriorityBatch{Offset: &minus}, []int{0, -20, -26, 22}},
		{MemberPriorityBatch{Sequence: &PrioritySequence{&initial, -2, 2}}, []int{1000, 996, 996, 994}},
		{MemberPriorityBatch{Sequence: &PrioritySequence{&initial, 1, 3}}, []int{1000, 1000, 1001, 1001}},
	} {
		tt.batch.AccountIDs = []int64{9, 5, 4, 3}
		if err := tt.batch.Validate(7); err != nil {
			t.Fatal(err)
		}
		changes, err := tt.batch.Changes(current, map[int]int{1000: 1, 998: 2})
		if err != nil || len(changes) != len(tt.want) {
			t.Fatal(changes, err)
		}
		for i, change := range changes {
			if change.AccountID != tt.batch.AccountIDs[i] || change.Pool != nil || *change.Priority != tt.want[i] {
				t.Fatalf("change %d: %+v priority %d, want %d", i, change, *change.Priority, tt.want[i])
			}
		}
	}
}

func TestMemberPriorityBounds(t *testing.T) {
	initial, step := maxPriority, 1
	batch := MemberPriorityBatch{AccountIDs: []int64{2, 1}, Sequence: &PrioritySequence{&initial, step, 1}}
	current := map[int64]int{2: 10, 1: maxPriority}
	if changes, err := batch.Changes(current, map[int]int{}); err == nil || changes != nil {
		t.Fatal("ordinary sequence overflow must reject the batch")
	}
	if changes, err := batch.Changes(current, map[int]int{maxPriority: 1}); err != nil || *changes[1].Priority != maxPriority {
		t.Fatal("pre-existing occupancy should clamp at the boundary", err)
	}
	batch.Sequence.Step = math.MinInt
	if _, err := batch.Changes(current, map[int]int{}); err == nil {
		t.Fatal("accepted overflowing step")
	}
	batch.Sequence, batch.Offset = nil, &step
	if changes, err := batch.Changes(current, nil); err == nil || changes != nil {
		t.Fatal("offset overflow must reject the batch")
	}
}
