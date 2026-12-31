package routingbundle

import (
	"cmp"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

func (s *Snapshot) NativeHTTP(path string) (protocol.Interface, bool) {
	iface, ok := s.nativeHTTP[path]
	return iface, ok
}

// Build only after all retained or replaced bindings have been installed. User
// permissions and priorities live in the independently refreshed route graph.
func (root *runtimeRoot) indexed() *runtimeRoot {
	root.byIngress = make(map[ingressKey][]int64)
	for id, group := range root.groups {
		s := group.snapshot
		if s == nil || group.failure != "" {
			continue
		}
		for key, candidates := range s.byIngress {
			if len(candidates) > 0 && s.plans[key.model].Policy.Allows(s.nativeHTTP[key.path].Operation) {
				root.byIngress[key] = append(root.byIngress[key], id)
			}
		}
	}
	return root
}

type HostRoute struct {
	GroupID  int64
	Snapshot *Snapshot
	priority int
	rate     float64
}

// HasHostPool cheaply skips unrelated pools before decoding potentially large
// media bodies. This is not an admission decision: health, capacity and live
// membership are still checked by the resolver and again before dispatch.
func (s *Snapshot) HasHostPool(path, model string, available func(platform, accountType, pool, upstream string) bool) bool {
	key := ingressKey{canonicalModel(model), path}
	plan := s.plans[key.model]
	for _, index := range s.byIngress[key] {
		b := &plan.Candidates[index]
		if available(b.Platform, b.AccountType(), b.Pool, b.UpstreamModel) {
			return true
		}
	}
	return false
}

// HostRoutes captures all authorized matches from one publication. Never fall
// back from an explicit group, even if it is unbound or unauthorized.
func (r *Runtime) HostRoutes(groupID int64, path, model string, authorize func(int64) (int, float64, bool)) ([]HostRoute, error) {
	root := r.root.Load()
	if root == nil || root.blocked != "" {
		return nil, ErrNotReady
	}
	if groupID < 0 || authorize == nil {
		return nil, ErrDenied
	}
	key := ingressKey{canonicalModel(model), path}
	ids := root.byIngress[key]
	if groupID > 0 {
		group := root.groups[groupID]
		s := group.snapshot
		if s == nil || group.failure != "" || len(s.byIngress[key]) == 0 || !s.plans[key.model].Policy.Allows(s.nativeHTTP[path].Operation) {
			return nil, ErrDenied
		}
		ids = []int64{groupID}
	}
	routes := make([]HostRoute, 0, len(ids))
	for _, id := range ids {
		if priority, rate, ok := authorize(id); ok {
			routes = append(routes, HostRoute{id, root.groups[id].snapshot, priority, rate})
		}
	}
	if len(routes) == 0 {
		return nil, ErrDenied
	}
	OrderHostGroups(routes, func(r HostRoute) (int, float64) { return r.priority, r.rate })
	return routes, nil
}

// OrderHostGroups uses configured multipliers, not personal overrides. The
// initial permutation breaks exact ties without using IDs or database order.
func OrderHostGroups[T any](routes []T, rank func(T) (int, float64)) {
	if len(routes) < 2 {
		return
	}
	rand.Shuffle(len(routes), func(i, j int) { routes[i], routes[j] = routes[j], routes[i] })
	slices.SortFunc(routes, func(a, b T) int {
		ap, ar := rank(a)
		bp, br := rank(b)
		return cmp.Or(cmp.Compare(bp, ap), cmp.Compare(ar, br))
	})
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
