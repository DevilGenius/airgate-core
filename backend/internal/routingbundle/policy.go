package routingbundle

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"math/big"
	"regexp"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

var policyDecimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,12})?$`)

// Policy belongs to the published group snapshot, not the plugin contract.
// Zero repair budget and zero multiplier are explicit values, never defaults.
type Policy struct {
	MaxAttempts      int                         `json:"max_attempts"`
	MaxRepairs       int                         `json:"max_repairs"`
	TimeoutSeconds   int                         `json:"timeout_seconds"`
	Operations       map[protocol.Operation]bool `json:"operations,omitempty"`
	ChargeMultiplier string                      `json:"charge_multiplier"`
	RequestFee       string                      `json:"request_fee"`
}

func compilePolicy(raw jsontext.Value) (Policy, error) {
	p := Policy{MaxAttempts: 3, MaxRepairs: 1, TimeoutSeconds: 300, ChargeMultiplier: "1", RequestFee: "0"}
	if len(raw) != 0 {
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return Policy{}, errors.New("policy_snapshot must be an object")
		}
		// Null must not silently preserve a default, especially for monetary
		// settings. Unknown keys are rejected by the typed strict decoder.
		var fields map[string]jsontext.Value
		if err := json.Unmarshal(raw, &fields); err != nil {
			return Policy{}, err
		}
		for _, value := range fields {
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return Policy{}, errors.New("null policy field")
			}
		}
		if rawOperations := fields["operations"]; rawOperations != nil {
			var operations map[string]jsontext.Value
			if err := json.Unmarshal(rawOperations, &operations); err != nil {
				return Policy{}, err
			}
			for _, value := range operations {
				v := bytes.TrimSpace(value)
				if !bytes.Equal(v, []byte("true")) && !bytes.Equal(v, []byte("false")) {
					return Policy{}, errors.New("operation policy values must be boolean")
				}
			}
		}
		if err := decodeStrict(raw, &p); err != nil {
			return Policy{}, err
		}
	}
	if p.MaxAttempts < 1 || p.MaxAttempts > 32 || p.MaxRepairs < 0 || p.MaxRepairs >= p.MaxAttempts || p.TimeoutSeconds < 1 || p.TimeoutSeconds > 3600 {
		return Policy{}, errors.New("invalid execution budget")
	}
	for op := range p.Operations {
		if op == "" || len(op) > 128 || strings.TrimSpace(string(op)) != string(op) {
			return Policy{}, errors.New("invalid operation policy")
		}
	}
	for _, amount := range []string{p.ChargeMultiplier, p.RequestFee} {
		if len(amount) > 32 || !policyDecimal.MatchString(amount) {
			return Policy{}, errors.New("policy amounts require nonnegative decimal strings")
		}
	}
	return p, nil
}

func (p Policy) Allows(operation protocol.Operation) bool {
	allowed, specified := p.Operations[operation]
	return !specified || allowed
}

func clonePolicy(p Policy) Policy {
	if p.Operations != nil {
		operations := make(map[protocol.Operation]bool, len(p.Operations))
		for op, allowed := range p.Operations {
			operations[op] = allowed
		}
		p.Operations = operations
	}
	return p
}

// Charge applies the immutable group multiplier and one root-request fee to
// the delivered chain's charge base. Never call this per retry/repair attempt.
// API-key sell rates and ledger rounding are subsequent Core settlement steps.
func (p Policy) Charge(deliveredBase *big.Rat) (*big.Rat, error) {
	if deliveredBase == nil || deliveredBase.Sign() < 0 {
		return nil, errors.New("invalid delivered charge base")
	}
	if !policyDecimal.MatchString(p.ChargeMultiplier) || !policyDecimal.MatchString(p.RequestFee) {
		return nil, errors.New("uncompiled charge policy")
	}
	rate, ok := new(big.Rat).SetString(p.ChargeMultiplier)
	if !ok {
		return nil, errors.New("invalid charge multiplier")
	}
	fee, ok := new(big.Rat).SetString(p.RequestFee)
	if !ok {
		return nil, errors.New("invalid request fee")
	}
	return new(big.Rat).Add(new(big.Rat).Mul(deliveredBase, rate), fee), nil
}
