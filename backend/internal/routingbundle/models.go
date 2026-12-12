package routingbundle

import (
	"github.com/DevilGenius/airgate-sdk/protocol"
	"slices"
)

func (s *Snapshot) NativeHTTP(path string) (protocol.Interface, bool) {
	iface, ok := s.nativeHTTP[path]
	return iface, ok
}
func (s *Snapshot) NativeModels() []string {
	visible := map[string]bool{}
	for index, candidates := range s.byIngress {
		if !s.plans[index.model].Policy.Allows(s.nativeHTTP[index.path].Operation) {
			continue
		}
		for _, i := range candidates {
			binding := s.plans[index.model].Candidates[i]
			if s.executors[binding.Platform] != nil {
				visible[index.model] = true
				break
			}
		}
	}
	names := make([]string, 0, len(visible))
	for name := range visible {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
