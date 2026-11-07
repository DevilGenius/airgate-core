package attempt

import (
	"math/big"
	"testing"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

func TestSettlementReplacementKeepsActualButDiscardsReplacedCharge(t *testing.T) {
	_, _, cost := journalFixture()
	chain := SettlementChain{}
	if err := chain.Add("replaced", *cost); err != nil {
		t.Fatal(err)
	}
	chain.Replaced()
	if err := chain.Add("delivered", *cost); err != nil {
		t.Fatal(err)
	}
	if err := chain.Add("repair", *cost); err != nil {
		t.Fatal(err)
	}
	totals, err := chain.Delivered(routingbundle.Policy{ChargeMultiplier: "2", RequestFee: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if totals.Actual["USD"].Cmp(big.NewRat(1, 1)) != 0 || totals.Charge.Cmp(big.NewRat(15, 7)) != 0 {
		t.Fatal(totals)
	}
	if len(totals.DeliveredAttempts) != 2 {
		t.Fatal("replaced generation charged")
	}
	totals.Actual["USD"].SetInt64(99)
	second, _ := chain.Delivered(routingbundle.Policy{ChargeMultiplier: "2", RequestFee: "1"})
	if second.Actual["USD"].Cmp(big.NewRat(1, 1)) != 0 {
		t.Fatal("mutable totals escaped")
	}
	if err := chain.Add("repair", *cost); err == nil {
		t.Fatal("duplicate attempt charged")
	}
}

func TestSettlementDoesNotConvertCurrenciesOrChargeEmptyChain(t *testing.T) {
	_, _, cost := journalFixture()
	chain := SettlementChain{}
	if _, err := chain.Delivered(routingbundle.Policy{ChargeMultiplier: "1", RequestFee: "1"}); err == nil {
		t.Fatal("empty chain charged")
	}
	if err := chain.Add("a", *cost); err != nil {
		t.Fatal(err)
	}
	cost.Charge.Currency = "EUR"
	if err := chain.Add("b", *cost); err == nil {
		t.Fatal("charge currency silently converted")
	}
	cost.Charge.Currency = "USD"
	cost.Actual.Currency = "EUR"
	if err := chain.Add("b", *cost); err != nil {
		t.Fatal(err)
	}
	totals, err := chain.Delivered(routingbundle.Policy{ChargeMultiplier: "1", RequestFee: "0"})
	if err != nil || len(totals.Actual) != 2 {
		t.Fatal(totals, err)
	}
}
