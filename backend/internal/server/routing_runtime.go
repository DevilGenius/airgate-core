package server

import (
	"context"
	"errors"
	"sort"

	"github.com/DevilGenius/airgate-core/internal/routegraph"
	"github.com/DevilGenius/airgate-core/internal/routingbundle"
	"github.com/DevilGenius/airgate-sdk/execution"
)

func (s *Server) initRoutingRuntime() {
	s.routingRuntime = &routingbundle.Runtime{}
	s.routingPublisher = &routingbundle.Publisher{
		RefreshCredentials: func(ctx context.Context) error { return routegraph.RefreshCredentialGroups(ctx, s.db) },
		Store:              s.routingCatalog,
		Runtime:            s.routingRuntime,
		Discover: func(ctx context.Context, catalog routingbundle.Catalog) (routingbundle.Validation, map[string]execution.Executor, error) {
			if s.pluginMgr == nil {
				return nil, nil, errors.New("plugin manager unavailable")
			}
			return s.pluginMgr.DiscoverExecution(ctx, catalogPlatforms(catalog))
		},
	}
	if s.pluginMgr != nil {
		s.pluginMgr.SetRoutingRuntime(s.routingRuntime)
		s.routingPublisher.ExecutionChanges = s.pluginMgr.ExecutionChanges()
	}
}

func catalogPlatforms(catalog routingbundle.Catalog) []string {
	seen := make(map[string]bool)
	for _, target := range catalog.Targets {
		if target.Enabled {
			seen[target.Platform] = true
		}
	}
	platforms := make([]string, 0, len(seen))
	for platform := range seen {
		platforms = append(platforms, platform)
	}
	sort.Strings(platforms)
	return platforms
}
