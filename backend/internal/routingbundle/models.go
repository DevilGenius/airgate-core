package routingbundle

import (
	"maps"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func (s *Snapshot) NativeHTTP(path string) (protocol.Interface, bool) {
	iface, ok := s.nativeHTTP[path]
	return iface, ok
}

// CaptureRequest chooses one authorized binding for a Host request from a
// single immutable root. An explicit group is never replaced. Auto selection
// uses group priority, then stable ID; no platform or model-name guessing.
func (r *Runtime) CaptureRequest(groupID int64, path, model string, authorize func(int64) (int, bool)) (int64, *Snapshot, error) {
	root := r.root.Load()
	if root == nil || root.blocked != "" {
		return 0, nil, ErrNotReady
	}
	if groupID < 0 || authorize == nil {
		return 0, nil, ErrDenied
	}
	key := ingressKey{canonicalModel(model), path}
	var chosen int64
	var bestPriority int
	for id, group := range root.groups {
		if groupID > 0 && id != groupID || group.snapshot == nil || group.failure != "" {
			continue
		}
		s := group.snapshot
		if len(s.byIngress[key]) == 0 || !s.plans[key.model].Policy.Allows(s.nativeHTTP[path].Operation) {
			continue
		}
		priority, ok := authorize(id)
		if ok && (chosen == 0 || priority > bestPriority || priority == bestPriority && id < chosen) {
			chosen, bestPriority = id, priority
		}
	}
	if chosen == 0 {
		return 0, nil, ErrDenied
	}
	return chosen, root.groups[chosen].snapshot, nil
}

func (s *Snapshot) NativeModels() []string {
	visible := make(map[string]bool)
	s.collectModels(visible, "", "", false)
	return slices.Sorted(maps.Keys(visible))
}

// RequestModels is a single read of the current routing root. Authorization
// must precede catalog union: a shared bundle does not imply shared access.
func (r *Runtime) RequestModels(allowed func(int64) bool, platform, operation string) ([]string, error) {
	if r == nil || allowed == nil {
		return nil, ErrNotReady
	}
	root := r.root.Load()
	if root == nil || root.blocked != "" {
		return nil, ErrNotReady
	}
	visible := make(map[string]bool)
	seen := make(map[int64]bool)
	for id, group := range root.groups {
		s := group.snapshot
		if s == nil || group.failure != "" || seen[s.id] || !allowed(id) {
			continue
		}
		seen[s.id] = true
		s.collectModels(visible, platform, operation, false)
	}
	return slices.Sorted(maps.Keys(visible)), nil
}

// ProbeModels exposes physical names only to Core's account diagnostics.
// It is never used to infer a user's requested model or select a platform.
func (r *Runtime) ProbeModels(platform string, groupID int64) []string {
	if r == nil || platform == "" {
		return nil
	}
	root := r.root.Load()
	if root == nil || root.blocked != "" {
		return nil
	}
	out := make(map[string]bool)
	seen := make(map[int64]bool)
	for id, group := range root.groups {
		s := group.snapshot
		if groupID > 0 && groupID != id || s == nil || group.failure != "" || seen[s.id] {
			continue
		}
		seen[s.id] = true
		s.collectModels(out, platform, "generate", true)
	}
	return slices.Sorted(maps.Keys(out))
}

func (s *Snapshot) collectModels(out map[string]bool, platform, operation string, physical bool) {
	for index, candidates := range s.byIngress {
		iface := s.nativeHTTP[index.path]
		plan := s.plans[index.model]
		if !plan.Policy.Allows(iface.Operation) || operation != "" && operation != string(iface.Operation) && !strings.HasPrefix(string(iface.Operation), operation+".") {
			continue
		}
		for _, i := range candidates {
			b := plan.Candidates[i]
			if s.executors[b.Platform] == nil || platform != "" && b.Platform != platform {
				continue
			}
			if physical {
				out[b.UpstreamModel] = true
			} else {
				out[index.model] = true
				break
			}
		}
	}
}
