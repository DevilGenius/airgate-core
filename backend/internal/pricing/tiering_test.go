package pricing

import (
	"fmt"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
)

func tierFixture() (Spec, metering.Scheme) {
	s := metering.Scheme{ID: "tokens", Version: 1, Dimensions: metering.TokenDimensions()}
	rates := func(amount, output string) []Rate {
		r := []Rate{}
		for _, d := range s.Dimensions {
			v := amount
			if d == "output" {
				v = output
			}
			r = append(r, Rate{Dimension: d, Amount: v, Per: "1"})
		}
		return r
	}
	return Spec{Key: "p", Currency: "USD", Scheme: s.ID, Version: 1, Rates: rates("1", "2"), Tiering: &Tiering{Sum: []string{"input", "cache_read", "cache_write"}, Bands: []Band{{From: "272000", Rates: rates("3", "5")}}}}, s
}

func TestLongContextWholeAttemptBoundary(t *testing.T) {
	spec, s := tierFixture()
	p, err := Compile(spec, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []int{271999, 272000, 272001} {
		// Cache counts participate even when partitioned into separate items.
		u := metering.Measurement{Scheme: s.ID, Version: 1, Complete: true, Items: []metering.Item{
			{Dimensions: map[string]string{"input": fmt.Sprint(input - 30), "output": "10"}},
			{Dimensions: map[string]string{"cache_read": "20", "cache_write": "10"}},
		}}
		cost, err := p.Calculate(u)
		if err != nil {
			t.Fatal(err)
		}
		want := input + 20
		if input >= 272000 {
			want = input*3 + 50
		}
		if cost.Amount.RatString() != fmt.Sprint(want) {
			t.Fatalf("input %d: got %s want %d", input, cost.Amount, want)
		}
	}
	// Large output alone must not select the long-context tier.
	cost, err := p.Calculate(metering.Measurement{Scheme: s.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1", "output": "300000", "cache_read": "0", "cache_write": "0"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if cost.Amount.RatString() != "600001" {
		t.Fatal(cost.Amount)
	}
}

func TestInvalidTierConfigurationBlocksCompile(t *testing.T) {
	for _, mutate := range []func(*Spec){
		func(s *Spec) { s.Tiering.Sum = []string{"input", "input"} },
		func(s *Spec) { s.Tiering.Sum = []string{"unknown"} },
		func(s *Spec) { s.Tiering.Bands[0].From = "0" },
		func(s *Spec) { s.Tiering.Bands[0].From = "272000.5" },
		func(s *Spec) { s.Tiering.Bands = append(s.Tiering.Bands, s.Tiering.Bands[0]) },
		func(s *Spec) { s.Tiering.Bands[0].Rates = s.Tiering.Bands[0].Rates[:1] },
		func(s *Spec) {
			s.Tiering.Bands[0].Rates = append(s.Tiering.Bands[0].Rates, s.Tiering.Bands[0].Rates[0])
		},
	} {
		spec, scheme := tierFixture()
		mutate(&spec)
		if _, err := Compile(spec, scheme); err == nil {
			t.Fatal("invalid tier accepted")
		}
	}
}

func TestTierCoverageIncludesAttributes(t *testing.T) {
	spec, scheme := coveredPrice()
	spec.Tiering = &Tiering{Sum: []string{"input"}, Bands: []Band{{From: "272000", Rates: spec.Rates[:1]}}}
	if _, err := Compile(spec, scheme); err == nil {
		t.Fatal("tier with incomplete attribute coverage accepted")
	}
	spec.Tiering.Bands[0].Rates = spec.Rates
	if _, err := Compile(spec, scheme); err != nil {
		t.Fatal(err)
	}
}
