package routingbundle

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// DraftStore executes prepare against the normalized candidate while the
// draft version is locked. The publisher installs the snapshot only after commit.
type DraftStore interface {
	Draft(context.Context, int64) (Draft, error)
	PublishedDigest(context.Context, int64, int64, string) (int64, string, error)
	PriorPublication(context.Context, int64, string) (PublishResult, bool, error)
	CommitPublication(context.Context, Publication, func(Catalog) (StoredArtifact, error)) (int64, error)
}

type Publication struct {
	BundleID, BaseRevision int64 // stable configuration, zero revision for first publication
	DraftID, DraftVersion  int64 // saved candidate, or no ID for an inline replacement
	OperationID            string
	Replacement            *Replacement
}

// PublishDraft has no intermediate durable state. Failed validation, CAS or
// readiness checks roll back the entire normalized candidate to its draft.
func (p *Publisher) PublishDraft(ctx context.Context, r DraftStore, id, draftVersion int64, operationID string) (PublishResult, error) {
	if _, err := uuid.Parse(operationID); err != nil {
		return PublishResult{}, &DraftError{errors.New("invalid operation_id")}
	}
	prior, found, err := r.PriorPublication(ctx, id, operationID)
	if err != nil || found {
		return prior, err
	}
	d, err := r.Draft(ctx, id)
	if err != nil {
		return PublishResult{}, err
	}
	if d.State != "draft" || d.DraftVersion != draftVersion {
		return PublishResult{}, &DraftError{errors.New("draft version conflict")}
	}
	source, err := DecodeCatalog(d.Payload)
	if err != nil {
		return PublishResult{}, err
	}
	publication := Publication{BundleID: id, DraftID: id, DraftVersion: draftVersion, OperationID: operationID}
	if d.Revision > 0 {
		if d.BaseBundleID == nil {
			return PublishResult{}, &DraftError{errors.New("update draft missing base bundle")}
		}
		publication.BundleID, publication.BaseRevision = *d.BaseBundleID, d.Revision
		same, err := unchangedPublication(ctx, r, publication.BundleID, d.Revision, d.Title, source)
		if err != nil {
			return PublishResult{}, err
		}
		if same {
			return PublishResult{}, &DraftError{errors.New("draft is identical to the published configuration")}
		}
	}
	source.ID = publication.BundleID
	return p.publish(ctx, r, source, publication)
}

type Replacement struct {
	Revision int64          `json:"revision"`
	Title    string         `json:"title"`
	Payload  jsontext.Value `json:"payload"`
	Actor    string         `json:"-"`
}

// NormalizePublication applies the same defaults and model-key order as the
// immutable source read back from PostgreSQL. Request and route order is kept.
func (c *Catalog) NormalizePublication() {
	if c.Models == nil {
		c.Models = []Model{}
	}
	slices.SortFunc(c.Models, func(a, b Model) int { return strings.Compare(a.Key, b.Key) })
	for i := range c.Models {
		m := &c.Models[i]
		if m.DisplayName == "" {
			m.DisplayName = m.Key
		}
		if len(m.Capabilities) == 0 {
			m.Capabilities = jsontext.Value(`{}`)
		}
	}
	if c.Contracts == nil {
		c.Contracts = []Contract{}
	}
	if len(c.PolicySnapshot) == 0 {
		c.PolicySnapshot = jsontext.Value(`{}`)
	}
}

// ReplacePublished advances a stable configuration without rebinding groups or
// changing any target referenced by the attempt journal.
func (p *Publisher) ReplacePublished(ctx context.Context, r DraftStore, id int64, change Replacement) (PublishResult, error) {
	if id <= 0 || change.Revision <= 0 || change.Actor == "" || len(change.Payload) > 16<<20 {
		return PublishResult{}, &DraftError{errors.New("invalid replacement identity, revision, actor or size")}
	}
	if strings.TrimSpace(change.Title) == "" {
		return PublishResult{}, &DraftError{errors.New("configuration title required")}
	}
	source, err := DecodeCatalog(change.Payload)
	if err != nil {
		return PublishResult{}, err
	}
	if source.ID != 0 && source.ID != id {
		return PublishResult{}, &DraftError{errors.New("configuration identity mismatch")}
	}
	if source.ID != 0 {
		source.ID = 0
		change.Payload, err = json.Marshal(source)
		if err != nil {
			return PublishResult{}, err
		}
	}
	same, err := unchangedPublication(ctx, r, id, change.Revision, change.Title, source)
	if err != nil {
		return PublishResult{}, err
	}
	if same {
		return PublishResult{BundleID: id, Revision: change.Revision}, nil
	}
	source.ID = id
	return p.publish(ctx, r, source, Publication{BundleID: id, BaseRevision: change.Revision, DraftVersion: 1, OperationID: uuid.NewString(), Replacement: &change})
}

// Compare with the version ID embedded in the receipt, not the stable ID.
func unchangedPublication(ctx context.Context, r DraftStore, id, revision int64, title string, source Catalog) (bool, error) {
	version, expected, err := r.PublishedDigest(ctx, id, revision, title)
	if err != nil || version == 0 {
		return false, err
	}
	source.ID = version
	source.NormalizePublication()
	actual, _, err := digest(source)
	return actual == expected, err
}

func (p *Publisher) publish(ctx context.Context, r DraftStore, source Catalog, publication Publication) (PublishResult, error) {
	if p.Runtime != nil {
		p.Runtime.writer.Lock()
		defer p.Runtime.writer.Unlock()
	}
	// Serialize discovery too: a reload may retire the captured executors.
	validation, executors, err := p.discover(ctx, source)
	if err != nil {
		return PublishResult{}, err
	}
	var snapshot *Snapshot
	eventID, err := r.CommitPublication(ctx, publication, func(normalized Catalog) (StoredArtifact, error) {
		candidate, artifact, err := compileArtifact(normalized, validation)
		if err != nil {
			return StoredArtifact{}, &DraftError{err}
		}
		hash, data, err := digest(artifact)
		if err != nil {
			return StoredArtifact{}, err
		}
		_, requirements, err := digest(artifact.Requirements)
		if err != nil {
			return StoredArtifact{}, err
		}
		candidate.digest = hash
		candidate.executors = executors
		snapshot = candidate
		return StoredArtifact{Compiler: artifact.Compiler, SourceDigest: artifact.SourceDigest, ArtifactDigest: hash, Requirements: requirements, Artifact: data}, nil
	})
	if err != nil {
		return PublishResult{}, err
	}
	if p.Runtime != nil {
		p.Runtime.swapPublished(source.ID, snapshot)
	}
	return PublishResult{BundleID: source.ID, Revision: publication.BaseRevision + 1, EventID: eventID}, nil
}
