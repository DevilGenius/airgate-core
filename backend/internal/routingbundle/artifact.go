package routingbundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

const CompilerVersion = "routing-v1"

type Requirements struct {
	ExecutionContract int `json:"execution_contract"`
}

type Artifact struct {
	PriceSchemas map[string]string       `json:"price_schemas"`
	Compiler     string                  `json:"compiler"`
	Requirements Requirements            `json:"requirements"`
	BundleID     int64                   `json:"bundle_id"`
	SourceDigest string                  `json:"source_digest"`
	Groups       map[int64]artifactGroup `json:"groups"`
}

type artifactGroup struct {
	Rules []artifactRule          `json:"rules"`
	Auto  map[string]artifactPlan `json:"auto"`
}

type artifactRule struct {
	When  when                    `json:"when"`
	Deny  bool                    `json:"deny"`
	Plans map[string]artifactPlan `json:"plans"`
}

type artifactPlan struct {
	Requested   string            `json:"requested"`
	Mapped      string            `json:"mapped"`
	Effective   string            `json:"effective"`
	ChargePrice string            `json:"charge_price"`
	Candidates  []artifactBinding `json:"candidates"`
}

type artifactBinding struct {
	ContractSignature string      `json:"contract_signature"`
	Target            string      `json:"target"`
	Model             string      `json:"model"`
	Channel           string      `json:"channel"`
	Platform          string      `json:"platform"`
	UpstreamModel     string      `json:"upstream_model"`
	Protocol          protocol.ID `json:"protocol"`
	Priority          int         `json:"priority"`
	ActualPrice       string      `json:"actual_price"`
}

// Canonical JSON survives PostgreSQL jsonb whitespace and object-key rewriting.
// UseNumber preserves integer precision, including large credential identifiers.
func canonical(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func digest(value any) (string, []byte, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", nil, err
	}
	data, err = canonical(data)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), data, nil
}

func plansArtifact(plans map[string]Plan) map[string]artifactPlan {
	result := make(map[string]artifactPlan, len(plans))
	for key, p := range plans {
		x := artifactPlan{Requested: p.RequestedModel, Mapped: p.MappedModel, Effective: p.EffectiveModel, ChargePrice: p.ChargePrice.Key()}
		for _, b := range p.Candidates {
			x.Candidates = append(x.Candidates, artifactBinding{ContractSignature: b.contractSignature, Target: b.TargetKey, Model: b.RegisteredModel, Channel: b.ChannelKey, Platform: b.Platform, UpstreamModel: b.UpstreamModel, Protocol: b.Protocol, Priority: b.Priority, ActualPrice: b.ActualPrice.Key()})
		}
		result[key] = x
	}
	return result
}

func compileArtifact(c Catalog, validation Validation) (*Snapshot, Artifact, error) {
	snapshot, err := Compile(c, validation)
	if err != nil {
		return nil, Artifact{}, err
	}
	sourceDigest, _, err := digest(c)
	if err != nil {
		return nil, Artifact{}, err
	}
	snapshot.sourceDigest = sourceDigest
	a := Artifact{Compiler: CompilerVersion, Requirements: Requirements{execution.ContractVersion}, BundleID: c.ID, SourceDigest: sourceDigest, Groups: make(map[int64]artifactGroup)}
	a.PriceSchemas = snapshot.priceSchemas
	for id, g := range snapshot.groups {
		x := artifactGroup{Auto: plansArtifact(g.auto)}
		for _, rule := range g.rules {
			x.Rules = append(x.Rules, artifactRule{When: rule.when, Deny: rule.deny, Plans: plansArtifact(rule.plans)})
		}
		a.Groups[id] = x
	}
	return snapshot, a, nil
}

type StoredArtifact struct {
	Compiler       string
	SourceDigest   string
	ArtifactDigest string
	Requirements   json.RawMessage
	Artifact       json.RawMessage
}

// Verify checks persisted hashes AND independently reproduces compiled plans.
// A structurally valid JSON blob is not enough to activate a bundle. Only frozen
// published/prepared sources are passed here, never editor drafts.
func Verify(c Catalog, stored StoredArtifact, validation Validation) (*Snapshot, error) {
	if stored.Compiler != CompilerVersion {
		return nil, fmt.Errorf("unsupported compiler %q", stored.Compiler)
	}
	var requirements Requirements
	if err := decodeStrict(stored.Requirements, &requirements); err != nil {
		return nil, err
	}
	if requirements.ExecutionContract != execution.ContractVersion {
		return nil, fmt.Errorf("unsupported execution contract %d", requirements.ExecutionContract)
	}
	actualDigest, _, err := digest(stored.Artifact)
	if err != nil || actualDigest != stored.ArtifactDigest {
		return nil, fmt.Errorf("compiled artifact checksum mismatch")
	}
	s, expected, err := compileArtifact(c, validation)
	if err != nil {
		return nil, err
	}
	if expected.SourceDigest != stored.SourceDigest {
		return nil, fmt.Errorf("catalog checksum mismatch")
	}
	expectedDigest, _, err := digest(expected)
	if err != nil {
		return nil, err
	}
	if expectedDigest != stored.ArtifactDigest {
		return nil, fmt.Errorf("compiled plans differ from validated catalog")
	}
	return s, nil
}
