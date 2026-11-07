package routingbundle

import (
	"context"
	"errors"
	"sync"
)

// LocalIngress is a publication barrier for an explicitly single-node
// deployment. Multi-node deployments must supply their version-aware
// coordinator instead; this type makes no cluster-wide readiness claim.
// The read lock is held only during snapshot capture, never during generation.
type LocalIngress struct {
	mu      sync.RWMutex
	runtime *Runtime
}

func NewLocalIngress(runtime *Runtime) (*LocalIngress, error) {
	if runtime == nil {
		return nil, errors.New("routing runtime required")
	}
	return &LocalIngress{runtime: runtime}, nil
}

func (g *LocalIngress) CaptureGroup(groupID, expectedBundle int64) (*Snapshot, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.runtime.CaptureGroup(groupID, expectedBundle)
}

// WithReady is invoked only after Publisher has verified the frozen artifact.
// Publish and local activation run behind one barrier. In-flight requests own
// the previous snapshot and are not interrupted or repriced.
func (g *LocalIngress) WithReady(ctx context.Context, release Release, commit func(context.Context) error) error {
	if release.BundleID <= 0 || release.SourceDigest == "" || release.ArtifactDigest == "" || commit == nil {
		return errors.New("invalid publication release")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return commit(ctx)
}
