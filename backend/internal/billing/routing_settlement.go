package billing

import (
	"encoding/json/v2"
	"errors"
	"math/big"
	"regexp"

	"github.com/DevilGenius/airgate-core/internal/routingbundle"
)

// RequestRecord is pinned before execution. Never use live rates or a client
// supplied owner when posting (or later correcting) a request.
type RequestRecord struct {
	RequestID                                     string
	HostPlugin                                    string `json:"host_plugin,omitempty"`
	OriginName                                    string `json:"origin_name,omitempty"`
	BundleID, GroupID, UserID, APIKeyID           int64
	RequestedModel, RuntimeDigest, ChargePriceKey string
	Policy                                        routingbundle.Policy
	SellRate                                      string
}

var settlementDecimal = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]{1,12})?$`)

func (r RequestRecord) Identity() ([]byte, error) {
	validOwner := r.HostPlugin == "" && r.APIKeyID > 0 || r.HostPlugin != "" && len(r.HostPlugin) <= 128 && r.APIKeyID == 0 && r.SellRate == "1"
	if r.RequestID == "" || r.BundleID <= 0 || r.GroupID <= 0 || r.UserID <= 0 || !validOwner || r.RequestedModel == "" || r.ChargePriceKey == "" || len(r.SellRate) > 32 || !settlementDecimal.MatchString(r.SellRate) {
		return nil, errors.New("invalid root settlement identity")
	}
	rate, ok := new(big.Rat).SetString(r.SellRate)
	if !ok || rate.Cmp(big.NewRat(100, 1)) > 0 {
		return nil, errors.New("invalid key sell rate")
	}
	if _, err := r.Policy.Charge(new(big.Rat)); err != nil {
		return nil, err
	}
	// The exact encoding also participates in the permanent completion receipt.
	return json.Marshal(r, json.Deterministic(true))
}

// Settlement records rounded postings separately from the exact charge.
type Settlement struct {
	Provisional       bool              `json:"provisional,omitzero"`
	Delivered         []string          `json:"delivered_attempts"`
	Currency          string            `json:"currency"`
	Debit             string            `json:"user_debit"`
	Billed            string            `json:"key_billed"`
	Actual            map[string]string `json:"actual_costs"`
	ChargeNumerator   string            `json:"charge_numerator"`
	ChargeDenominator string            `json:"charge_denominator"`
}

// LedgerAmount is the only rounding boundary for the USD numeric(20,8) ledger.
func LedgerAmount(value *big.Rat) (string, error) {
	if value == nil || value.Sign() < 0 || value.Cmp(big.NewRat(1_000_000_000_000, 1)) >= 0 {
		return "", errors.New("settlement outside ledger range")
	}
	text := value.FloatString(8)
	if text == "1000000000000.00000000" {
		return "", errors.New("rounded settlement outside ledger range")
	}
	return text, nil
}

// Price rounds the owner debit and reseller charge independently, never a
// per-attempt amount or a delta. It preserves delivery and actual cost evidence.
func (s Settlement) Price(charge *big.Rat, sellRate string) (Settlement, error) {
	if s.Currency != "USD" || len(s.Delivered) == 0 {
		return Settlement{}, errors.New("invalid settlement currency or delivery")
	}
	sell, ok := new(big.Rat).SetString(sellRate)
	if !ok || sell.Sign() < 0 || sell.Cmp(big.NewRat(100, 1)) > 0 {
		return Settlement{}, errors.New("invalid sell rate")
	}
	var err error
	s.Debit, err = LedgerAmount(charge)
	if err != nil {
		return Settlement{}, err
	}
	s.Billed, err = LedgerAmount(new(big.Rat).Mul(charge, sell))
	if err != nil {
		return Settlement{}, err
	}
	s.ChargeNumerator, s.ChargeDenominator = charge.Num().String(), charge.Denom().String()
	return s, nil
}
