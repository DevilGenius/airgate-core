package pricing

import (
	"errors"
	"testing"

	"github.com/DevilGenius/airgate-sdk/metering"
)

func TestExactCostAndImmutablePlan(t *testing.T) {
	spec := Spec{Key: "p", Currency: "USD", Scheme: "tokens", Version: 1,
		Rates: []Rate{{Dimension: "input", Amount: "0.1", Per: "3"}}}
	p, err := Compile(spec, metering.Scheme{ID: spec.Scheme, Version: spec.Version, Dimensions: []string{"input"}})
	if err != nil {
		t.Fatal(err)
	}
	spec.Rates[0].Amount = "999"
	cost, err := p.Calculate(metering.Measurement{Scheme: "tokens", Version: 1, Complete: true,
		Items: []metering.Item{{Dimensions: map[string]string{"input": "3"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if cost.Amount.RatString() != "1/10" {
		t.Fatal(cost.Amount)
	}
	cost.Amount.SetInt64(999)
	cost, err = p.Calculate(metering.Measurement{Scheme: "tokens", Version: 1, Complete: true,
		Items: []metering.Item{{Dimensions: map[string]string{"input": "3"}}}})
	if err != nil || cost.Amount.RatString() != "1/10" {
		t.Fatalf("plan mutated: %v %v", cost, err)
	}
}

func TestPriceRejectsInvalidDecimal(t *testing.T) {
	for _, value := range []string{"", "NaN", "Inf", "-1", "1/3", "1e3", " 1", "01"} {
		_, err := Compile(Spec{Key: "p", Currency: "USD", Scheme: "tokens", Version: 1,
			Rates: []Rate{{Dimension: "input", Amount: value, Per: "1"}}}, metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input"}})
		if err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestUnknownUsageIsNotFree(t *testing.T) {
	p, err := Compile(Spec{Key: "free", Currency: "USD", Scheme: "tokens", Version: 1,
		Rates: []Rate{{Dimension: "input", Amount: "0", Per: "1"}}}, metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, usage := range []metering.Measurement{
		{Scheme: "tokens", Version: 1, Complete: false, Items: []metering.Item{{}}},
		{Scheme: "tokens", Version: 1, Complete: true},
	} {
		if _, err := p.Calculate(usage); !errors.Is(err, ErrIncompleteUsage) {
			t.Fatalf("got %v", err)
		}
	}
}

func TestMediaAndSearchQuantities(t *testing.T) {
	dimensions := []string{metering.OutputImages, metering.OutputVideoSeconds, metering.InputAudioSeconds, metering.SearchRequests}
	spec := Spec{Key: "media", Currency: "USD", Scheme: "multimodal", Version: 1}
	for _, dimension := range dimensions {
		spec.Rates = append(spec.Rates, Rate{Dimension: dimension, Amount: "1", Per: "1"})
	}
	p, err := Compile(spec, metering.Scheme{ID: spec.Scheme, Version: spec.Version, Dimensions: dimensions})
	if err != nil {
		t.Fatal(err)
	}
	u := metering.Measurement{Scheme: "multimodal", Version: 1, Complete: true, Items: []metering.Item{
		{Dimensions: map[string]string{metering.OutputImages: "1"}},
		{Dimensions: map[string]string{metering.OutputImages: "1"}},
		{Dimensions: map[string]string{metering.OutputVideoSeconds: "12.5"}},
		{Dimensions: map[string]string{metering.InputAudioSeconds: "3.25"}},
		{Dimensions: map[string]string{metering.SearchRequests: "4"}},
	}}
	cost, err := p.Calculate(u)
	if err != nil || cost.Amount.RatString() != "87/4" {
		t.Fatalf("%+v %v", cost, err)
	}
	u.Items[0].Dimensions[metering.OutputImages] = "0.5"
	if _, err := p.Calculate(u); err == nil {
		t.Fatal("fractional image count accepted")
	}
}

func TestUnsupportedPricingFactsFailClosed(t *testing.T) {
	for _, amount := range []string{"0", "1"} {
		p, err := Compile(Spec{Key: "p", Currency: "USD", Scheme: "tokens", Version: 1,
			Rates: []Rate{{Dimension: "input", Amount: amount, Per: "1"}}}, metering.Scheme{ID: "tokens", Version: 1, Dimensions: []string{"input"}})
		if err != nil {
			t.Fatal(err)
		}
		for _, attributes := range []map[string]string{
			{"service_tier": "priority"}, {"service_tier": "standard"},
			{"image_size": "1024x1024"}, {"image_quality": "high"},
			{"reasoning_tokens": "1"}, {"unknown": ""},
		} {
			usage := metering.Measurement{Scheme: "tokens", Version: 1, Complete: true,
				Items: []metering.Item{
					{Dimensions: map[string]string{"input": "2"}},
					{Dimensions: map[string]string{"input": "3"}, Attributes: attributes},
				}}
			cost, err := p.Calculate(usage)
			if !errors.Is(err, ErrUnsupportedAttributes) || cost.Amount != nil {
				t.Fatalf("attributes %v produced cost: %+v, error: %v", attributes, cost, err)
			}
		}
		for _, ttl := range []int64{300, 3600} {
			cost, err := p.Calculate(metering.Measurement{Scheme: "tokens", Version: 1, Complete: true,
				CacheTTLSeconds: &ttl, Items: []metering.Item{{Dimensions: map[string]string{"input": "1"}}}})
			if !errors.Is(err, ErrUnsupportedCacheTTL) || cost.Amount != nil {
				t.Fatalf("TTL %d produced cost: %+v, error: %v", ttl, cost, err)
			}
		}
		cost, err := p.Calculate(metering.Measurement{Scheme: "tokens", Version: 1, Complete: true,
			Items: []metering.Item{{Dimensions: map[string]string{"input": "1"}, Attributes: map[string]string{}}}})
		if err != nil || cost.Amount == nil {
			t.Fatalf("plain quantity rejected: %v", err)
		}
	}
}
