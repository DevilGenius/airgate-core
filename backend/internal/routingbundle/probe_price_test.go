package routingbundle

import (
	"errors"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

func TestProbePricingUsesExecutionDimensions(t *testing.T) {
	rates := func(input, output string) []pricing.Rate {
		return []pricing.Rate{
			{Dimension: "input", Amount: input, Per: "1000000"}, {Dimension: "output", Amount: output, Per: "1000000"},
			{Dimension: "cache_read", Amount: "0.4", Per: "1000000"}, {Dimension: "cache_write", Amount: "10", Per: "1000000"},
		}
	}
	card := ProbeCard{VersionID: 5, Model: "physical", Price: Price{Currency: "USD", Rates: rates("8", "40"), Tiering: &pricing.Tiering{Sum: []string{"input"}, Bands: []pricing.Band{{From: "272000", Rates: rates("16", "60")}}}}}
	for _, meter := range []metering.Scheme{generation.TokenMeter("chat"), generation.TokenMeter("responses"), generation.TokenMeter("messages"), generation.TokenMeter("gemini")} {
		usage := metering.Measurement{Scheme: meter.ID, Version: meter.Version, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "235", "output": "672", "cache_read": "100", "cache_write": "10"}}}}
		if meter.ID == generation.MessagesTokens {
			usage.CacheTTLSeconds = new(int64(300))
		}
		cost, err := PriceProbe([]ProbeCard{card, card}, card.Model, meter, usage)
		if err != nil || cost.Provisional || cost.Amount.FloatString(8) != "0.02890000" {
			t.Fatalf("%s: %+v %v", meter.ID, cost, err)
		}
		usage.Items = append(usage.Items, metering.Item{Dimensions: map[string]string{"input": "271765"}})
		cost, err = PriceProbe([]ProbeCard{card}, card.Model, meter, usage)
		if err != nil || cost.Amount.FloatString(8) != "4.39246000" {
			t.Fatalf("tier: %+v %v", cost, err)
		}
		usage.Complete = false
		cost, err = PriceProbe([]ProbeCard{card}, card.Model, meter, usage)
		if err != nil || !cost.Provisional {
			t.Fatalf("lost partial state: %+v %v", cost, err)
		}
	}
	meter := generation.TokenMeter("chat")
	usage := metering.Measurement{Scheme: meter.ID, Version: 1, Complete: true, Items: []metering.Item{{Dimensions: map[string]string{"input": "1", "output": "1", "cache_read": "0", "cache_write": "0"}}}}
	other := card
	other.Price.Rates = rates("7", "41")
	if _, err := PriceProbe([]ProbeCard{other, card}, card.Model, meter, usage); !errors.Is(err, ErrProbePriceConflict) {
		t.Fatalf("ambiguous pricing: %v", err)
	}
	if _, err := PriceProbe(nil, card.Model, meter, usage); !errors.Is(err, ErrProbePriceMissing) {
		t.Fatal(err)
	}
	other.Price.Rates = rates("0", "0")
	cost, err := PriceProbe([]ProbeCard{other}, card.Model, meter, usage)
	if err != nil || cost.Amount.Sign() != 0 {
		t.Fatalf("explicit zero: %+v %v", cost, err)
	}
	other.Price.Currency = "EUR"
	if _, err := PriceProbe([]ProbeCard{other}, card.Model, meter, usage); err == nil {
		t.Fatal("accepted non-USD price")
	}
	if _, err := PriceProbe([]ProbeCard{card}, "alias", meter, usage); err == nil {
		t.Fatal("accepted different physical model")
	}
	// Pricing a physical probe uses the model's tool cost, not the retail tool price.
	withTool := card
	withTool.ToolCosts = map[string]string{"web_search": "0.01"}
	usage.Items[0].Dimensions[metering.SearchRequests] = "2"
	cost, err = PriceProbe([]ProbeCard{withTool}, card.Model, meter, usage)
	if err != nil || cost.Amount.FloatString(8) != "0.02004800" {
		t.Fatalf("tool costs: %+v %v", cost, err)
	}
	usage.Version = 2
	if _, err := PriceProbe([]ProbeCard{card}, card.Model, meter, usage); err == nil {
		t.Fatal("accepted wrong meter version")
	}
}
