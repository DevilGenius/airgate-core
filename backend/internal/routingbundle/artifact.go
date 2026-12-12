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

const CompilerVersion = "request-catalog-v1"

type Requirements struct {
	ExecutionContract int `json:"execution_contract"`
}

type Artifact struct {
	PriceSchemas map[string]string       `json:"price_schemas"`
	Compiler     string                  `json:"compiler"`
	Requirements Requirements            `json:"requirements"`
	BundleID     int64                   `json:"bundle_id"`
	SourceDigest string                  `json:"source_digest"`
	Plan         map[string]artifactPlan `json:"plan"`
}

type artifactPlan struct {
	Policy     Policy            `json:"policy"`
	Requested  string            `json:"requested"`
	MinEffort  string            `json:"min_effort,omitempty"`
	Candidates []artifactBinding `json:"candidates"`
}

type artifactBinding struct {
	ContractSignature string      `json:"contract_signature"`
	Target            string      `json:"target"`
	Model             string      `json:"model"`
	Channel           string      `json:"channel"`
	Platform          string      `json:"platform"`
	UpstreamModel     string      `json:"upstream_model"`
	Protocol          protocol.ID `json:"protocol"`
	Layer             int         `json:"layer"`
	ChargePrice       string      `json:"charge_price"`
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
		x := artifactPlan{Policy: clonePolicy(p.Policy), Requested: p.RequestedModel, MinEffort: p.MinEffort}
		for _, b := range p.Candidates {
			x.Candidates = append(x.Candidates, artifactBinding{ContractSignature: b.profile.Signature, Target: b.TargetKey, Model: b.RegisteredModel, Channel: b.ChannelKey, Platform: b.Platform, UpstreamModel: b.UpstreamModel, Protocol: b.Protocol, Layer: b.Layer, ChargePrice: b.ChargePrice.Key(), ActualPrice: b.ActualPrice.Key()})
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
	a := Artifact{Compiler: CompilerVersion, Requirements: Requirements{execution.ContractVersion}, BundleID: c.ID, SourceDigest: sourceDigest}
	a.PriceSchemas = snapshot.priceSchemas
	a.Plan = plansArtifact(snapshot.plans)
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
// published sources are passed here, never editor drafts.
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
