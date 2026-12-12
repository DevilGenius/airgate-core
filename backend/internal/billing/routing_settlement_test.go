package billing

import (
	"math/big"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

func TestLedgerRoundingIsExactAndBounded(t *testing.T) {
	for _, test := range []struct{ in, want string }{{"1/3", "0.33333333"}, {"1/200000000", "0.00000001"}, {"0", "0.00000000"}, {"999999999999.999999994", "999999999999.99999999"}} {
		value, _ := new(big.Rat).SetString(test.in)
		got, err := LedgerAmount(value)
		if err != nil || got != test.want {
			t.Fatalf("%s: %s %v", test.in, got, err)
		}
	}
	for _, text := range []string{"-1", "1000000000000", "999999999999.999999999"} {
		value, _ := new(big.Rat).SetString(text)
		if _, err := LedgerAmount(value); err == nil {
			t.Fatal("out of range ledger amount accepted", text)
		}
	}
}

func TestRootIdentityRequiresTrustedBillingOwner(t *testing.T) {
	r := RequestRecord{RequestID: "root", BundleID: 1, GroupID: 1, UserID: 1, APIKeyID: 2, RequestedModel: "a", ChargePriceKey: "model:a", SellRate: "0", Policy: routingbundle.Policy{ChargeMultiplier: "1", RequestFee: "0"}}
	if _, err := r.Identity(); err != nil {
		t.Fatal(err)
	}
	for _, sell := range []string{"", "NaN", "-1", "101", "1/2"} {
		r.SellRate = sell
		if _, err := r.Identity(); err == nil {
			t.Fatal("invalid sell rate accepted", sell)
		}
	}
	r.SellRate = "1"
	r.HostPlugin = "client"
	if _, err := r.Identity(); err == nil {
		t.Fatal("host supplied key")
	}
	r.APIKeyID = 0
	if _, err := r.Identity(); err != nil {
		t.Fatal(err)
	}
	r.HostPlugin = ""
	if _, err := r.Identity(); err == nil {
		t.Fatal("missing key on public request")
	}
	r.APIKeyID = 2
	r.UserID = 0
	if _, err := r.Identity(); err == nil {
		t.Fatal("unowned charge allowed")
	}
}
