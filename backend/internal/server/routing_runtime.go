package server

import (
	"context"
	"errors"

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
			return s.pluginMgr.DiscoverExecution(ctx, catalog)
		},
	}
	if s.pluginMgr != nil {
		s.pluginMgr.SetRoutingPublisher(s.routingPublisher)
		s.routingPublisher.ExecutionChanges = s.pluginMgr.ExecutionChanges()
	}
}
