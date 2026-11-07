package routingbundle

import (
	"errors"
	"math/big"
	"testing"
)

func TestPolicyCompilesExplicitZeroAndExactCharge(t *testing.T) {
	p, err := compilePolicy([]byte(`{"max_attempts":1,"max_repairs":0,"charge_multiplier":"0","request_fee":"0.1"}`))
	if err != nil {
		t.Fatal(err)
	}
	charge, err := p.Charge(big.NewRat(100, 3))
	if err != nil || charge.RatString() != "1/10" {
		t.Fatal(charge, err)
	}
	if p.MaxRepairs != 0 || p.MaxAttempts != 1 {
		t.Fatal("explicit zero lost")
	}
	for _, raw := range []string{`null`, `{"charge_multiplier":null}`, `{"charge_multiplier":1.2}`, `{"request_fee":"-1"}`, `{"max_attempts":1}`, `{"max_repairs":32}`, `{"unknown":true}`} {
		if _, err := compilePolicy([]byte(raw)); err == nil {
			t.Fatal("invalid policy accepted", raw)
		}
	}
}

func TestPolicyIsFrozenAndIncludedInArtifact(t *testing.T) {
	c := fixture()
	c.PolicySnapshot = []byte(`{"operations":{"generate":false},"charge_multiplier":"1.5"}`)
	s, artifact, err := compileArtifact(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(Request{Model: "a", Operation: "generate"}); !errors.Is(err, ErrDenied) {
		t.Fatal("denied operation routed")
	}
	p, err := s.Resolve(Request{Model: "a", Operation: "inspect"})
	if err != nil {
		t.Fatal(err)
	}
	p.Policy.Operations["generate"] = true
	if _, err := s.Resolve(Request{Model: "a", Operation: "generate"}); !errors.Is(err, ErrDenied) {
		t.Fatal("mutable policy escaped")
	}
	before, _, _ := digest(artifact)
	c.PolicySnapshot = []byte(`{"charge_multiplier":"2"}`)
	_, changed, err := compileArtifact(c, testValidation{})
	if err != nil {
		t.Fatal(err)
	}
	after, _, _ := digest(changed)
	if before == after {
		t.Fatal("policy omitted from artifact")
	}
}
