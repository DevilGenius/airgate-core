package routingbundle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"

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
	Policy       Policy                 `json:"policy"`
	ChargeMeters map[protocol.ID]string `json:"charge_meters"`
	ChargePrice  string                 `json:"charge_price"`
	Requested    string                 `json:"requested"`
	MinEffort    string                 `json:"min_effort,omitempty"`
	Candidates   []artifactBinding      `json:"candidates"`
}

type artifactBinding struct {
	ContractSignature string      `json:"contract_signature"`
	RouteID           string      `json:"route_id"`
	Pool              string      `json:"pool"`
	LayerAttempts     int         `json:"layer_attempts"`
	Model             string      `json:"model"`
	Platform          string      `json:"platform"`
	UpstreamModel     string      `json:"upstream_model"`
	Protocol          protocol.ID `json:"protocol"`
	Layer             int         `json:"layer"`
	ActualPrice       string      `json:"actual_price"`
	ActualMeter       string      `json:"actual_meter"`
	ExecutionMeter    string      `json:"execution_meter_digest"`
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
		x := artifactPlan{ChargePrice: p.ChargePriceKey(), Policy: clonePolicy(p.Policy), Requested: p.RequestedModel, MinEffort: p.MinEffort}
		x.ChargeMeters = maps.Clone(p.saleMeters)
		for _, b := range p.Candidates {
			x.Candidates = append(x.Candidates, artifactBinding{ContractSignature: b.profile.Signature, RouteID: b.RouteID, Pool: b.Pool, LayerAttempts: b.LayerAttempts, Model: b.RegisteredModel, Platform: b.Platform, UpstreamModel: b.UpstreamModel, Protocol: b.Protocol, Layer: b.Layer, ActualPrice: b.prices.ActualKey(), ActualMeter: b.CostMeter(), ExecutionMeter: b.prices.MeterDigest()})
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
	return snapshot, snapshotArtifact(snapshot, sourceDigest), nil
}

func snapshotArtifact(snapshot *Snapshot, sourceDigest string) Artifact {
	return Artifact{Compiler: CompilerVersion, Requirements: Requirements{execution.ContractVersion}, BundleID: snapshot.ID(), SourceDigest: sourceDigest, PriceSchemas: snapshot.priceSchemas, Plan: plansArtifact(snapshot.plans)}
}

type StoredArtifact struct {
	Compiler       string
	SourceDigest   string
	ArtifactDigest string
	Requirements   json.RawMessage
	Artifact       json.RawMessage
}

// The stored artifact is the immutable publication receipt, not executable
// input. Verify its checksum and link to the frozen source before discovery.
// Only the current compiler and current plugin descriptions build live plans.
func verifyPublication(c Catalog, stored StoredArtifact) error {
	if stored.Compiler != CompilerVersion {
		return fmt.Errorf("unsupported compiler %q", stored.Compiler)
	}
	var requirements Requirements
	if err := decodeStrict(stored.Requirements, &requirements); err != nil {
		return err
	}
	if requirements.ExecutionContract != execution.ContractVersion {
		return fmt.Errorf("unsupported execution contract %d", requirements.ExecutionContract)
	}
	actualDigest, _, err := digest(stored.Artifact)
	if err != nil || actualDigest != stored.ArtifactDigest {
		return fmt.Errorf("compiled artifact checksum mismatch")
	}
	var receipt struct {
		Compiler     string       `json:"compiler"`
		Requirements Requirements `json:"requirements"`
		BundleID     int64        `json:"bundle_id"`
		SourceDigest string       `json:"source_digest"`
	}
	if err := json.Unmarshal(stored.Artifact, &receipt); err != nil || receipt.BundleID != c.ID || receipt.SourceDigest != stored.SourceDigest || receipt.Compiler != stored.Compiler || receipt.Requirements != requirements {
		return fmt.Errorf("published artifact identity mismatch")
	}
	hash, _, err := digest(c)
	if err != nil || hash != stored.SourceDigest {
		return fmt.Errorf("catalog checksum mismatch")
	}
	return nil
}

// Verify rebuilds a runtime snapshot without executing or translating the
// historical plan. A change in the generated digest is not source corruption.
func Verify(c Catalog, stored StoredArtifact, validation Validation) (*Snapshot, error) {
	if err := verifyPublication(c, stored); err != nil {
		return nil, err
	}
	return compileRuntime(c, stored.SourceDigest, validation)
}

func compileRuntime(c Catalog, sourceDigest string, validation Validation) (*Snapshot, error) {
	s, err := Compile(c, validation)
	if err != nil {
		return nil, err
	}
	s.digest, _, err = digest(snapshotArtifact(s, sourceDigest))
	if err != nil {
		return nil, err
	}
	return s, nil
}
