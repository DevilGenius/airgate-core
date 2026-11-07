package routingbundle

import (
	"fmt"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"sort"
)

func (s *Snapshot) indexNativeHTTP() error {
	s.nativeHTTP = map[string]protocol.Interface{}
	index := func(plans map[string]Plan) error {
		for _, plan := range plans {
			for _, binding := range plan.Candidates {
				for _, endpoint := range binding.profile.Endpoints {
					for _, path := range endpoint.HTTPPaths {
						if existing, ok := s.nativeHTTP[path]; ok && existing != endpoint.Interface {
							return fmt.Errorf("conflicting native interfaces for %s", path)
						}
						s.nativeHTTP[path] = endpoint.Interface
					}
				}
			}
		}
		return nil
	}
	for _, rule := range s.plan.rules {
		if err := index(rule.plans); err != nil {
			return err
		}
	}
	return index(s.plan.auto)
}

func (s *Snapshot) NativeHTTP(path string) (protocol.Interface, bool) {
	i, ok := s.nativeHTTP[path]
	return i, ok
}

// NativeModels applies the full DSL for each registered ingress, not merely a
// model allowlist. Only models with an executable same-interface candidate show.
func (s *Snapshot) NativeModels() []string {
	all := map[string]bool{}
	for _, rule := range s.plan.rules {
		for model := range rule.plans {
			all[model] = true
		}
	}
	for model := range s.plan.auto {
		all[model] = true
	}
	result := []string{}
	for model := range all {
		visible := false
		for path, iface := range s.nativeHTTP {
			plan, err := s.Resolve(Request{Model: model, Protocol: iface.Protocol, Operation: iface.Operation, Method: "POST", Path: path})
			if err != nil {
				continue
			}
			for _, candidate := range plan.Candidates {
				for _, endpoint := range candidate.ExecutionProfile().Endpoints {
					if endpoint.Interface == iface && candidate.Executor() != nil {
						visible = true
					}
				}
			}
		}
		if visible {
			result = append(result, model)
		}
	}
	sort.Strings(result)
	return result
}
