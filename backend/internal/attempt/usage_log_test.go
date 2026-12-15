package attempt

import (
	"math/big"
	"testing"
	"time"

	"github.com/DevilGenius/airgate-core/internal/billing"
	"github.com/DevilGenius/airgate-sdk/metering"
)

func TestToolUsageLogReportsOnlyAdditiveToolFees(t *testing.T) {
	s := newUsageSummary(billing.RequestRecord{RequestID: "tools"}, UsageContext{}, time.Time{})
	for range 2 {
		s.observe(&metering.Measurement{Scheme: "openai.api.tokens", Version: 1, Complete: true,
			Items: []metering.Item{{Dimensions: map[string]string{"input": "10", metering.OutputImages: "1", metering.SearchRequests: "2"}}},
		})
		s.addCost(recordedCost{DimensionCosts: map[string]string{"input": "1/100", metering.OutputImages: "1/20", metering.SearchRequests: "1/50"}}, new(big.Rat))
	}
	if _, err := s.priced(big.NewRat(16, 100), "0.16", "0.16"); err != nil {
		t.Fatal(err)
	}
	md := s.record.UsageMetadata
	if md["openai.image.count"] != "2" || md["tool.image_generation.count"] != "2" || md["tool.web_search.count"] != "4" || s.record.InputCost != 0.02 || s.record.TotalCost != 0.16 {
		t.Fatal(s.record)
	}
	for name, want := range map[string]string{"web_search": "1/25", "image_generation": "1/10"} {
		got, ok := new(big.Rat).SetString(md["tool."+name+".base_cost"])
		if !ok || got.RatString() != want {
			t.Fatal(md)
		}
	}
}

func TestImageUsageLogCountsObservationsWithoutTokenPrices(t *testing.T) {
	s := newUsageSummary(billing.RequestRecord{RequestID: "edit"}, UsageContext{}, time.Time{})
	s.observe(&metering.Measurement{Scheme: "openai.images.outputs", Version: 1, Complete: true,
		Items: []metering.Item{{
			Dimensions: map[string]string{metering.OutputImages: "1"},
			Attributes: map[string]string{
				"input": "7025", "output": "196", "input_text_tokens": "1",
				metering.InputImageTokens: "7024", "image_size": "1024x1024",
			},
		}},
	})
	price := big.NewRat(6, 100)
	s.addCost(recordedCost{DimensionCosts: map[string]string{metering.OutputImages: price.RatString()}}, price)
	if _, err := s.priced(price, "0.06", "0"); err != nil {
		t.Fatal(err)
	}
	r := s.record
	if r.InputTokens != 7025 || r.OutputTokens != 196 || r.TotalCost != 0.06 || r.InputPrice != 0 || r.OutputPrice != 0 || r.InputCost != 0 || r.OutputCost != 0 {
		t.Fatalf("unexpected image usage or token cost: %+v", r)
	}
	for key, want := range map[string]string{"count": "1", "size": "1024x1024", "input_text_tokens": "1", "input_image_tokens": "7024"} {
		if got := r.UsageMetadata["openai.image."+key]; got != want {
			t.Errorf("image %s: got %q, want %q", key, got, want)
		}
	}
}
