package routingbundle

import (
	"errors"
	"strings"
)

type GroupMember struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Type     string `json:"type"`
	Pool     string `json:"pool"`
	Priority int    `json:"priority"`
}

type MemberChange struct {
	AccountID int64   `json:"account_id"`
	Pool      *string `json:"pool,omitempty"`
	Priority  *int    `json:"priority,omitempty"`
}

func MemberAccounts(group int64, changes []MemberChange) ([]int64, error) {
	ids := make([]int64, len(changes))
	for i, change := range changes {
		ids[i] = change.AccountID
		if change.Priority != nil && (*change.Priority < minPriority || *change.Priority > maxPriority) {
			return nil, &DraftError{errors.New("priority outside supported range")}
		}
		if change.Pool == nil && change.Priority == nil {
			return nil, &DraftError{errors.New("missing membership attributes")}
		}
		if change.Pool != nil && !poolKey.MatchString(*change.Pool) {
			return nil, &DraftError{errors.New("invalid pool key")}
		}
	}
	if err := validateMemberIDs(group, ids); err != nil {
		return nil, err
	}
	return ids, nil
}

func validateMemberIDs(group int64, ids []int64) error {
	if group <= 0 || len(ids) == 0 || len(ids) > 4096 {
		return &DraftError{errors.New("group and 1 to 4096 member changes required")}
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return &DraftError{errors.New("each member may be changed once")}
		}
		seen[id] = true
	}
	return nil
}

type BindingChange struct {
	GroupID int64  `json:"group_id"`
	Action  string `json:"action"`
}

func BindingGroups(bundleID int64, changes []BindingChange, actor string) ([]int64, []bool, error) {
	if bundleID <= 0 || len(changes) == 0 || len(changes) > 4096 || strings.TrimSpace(actor) == "" {
		return nil, nil, &DraftError{errors.New("published bundle, actor and 1 to 4096 binding changes required")}
	}
	ids := make([]int64, len(changes))
	attach := make([]bool, len(changes))
	seen := make(map[int64]bool, len(changes))
	for index, change := range changes {
		if change.GroupID <= 0 || seen[change.GroupID] || (change.Action != "bind" && change.Action != "unbind") {
			return nil, nil, &DraftError{errors.New("each group requires one bind or unbind action")}
		}
		seen[change.GroupID] = true
		ids[index] = change.GroupID
		attach[index] = change.Action == "bind"
	}
	return ids, attach, nil
}
