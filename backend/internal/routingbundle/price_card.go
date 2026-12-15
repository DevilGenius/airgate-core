package routingbundle

import (
	"errors"
	"fmt"

	"github.com/DevilGenius/airgate-core/internal/bridge"
	"github.com/DevilGenius/airgate-core/internal/pricing"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// auto is a binding rule, never a measurement identity. An omitted pair means
// auto; normalized catalog rows persist the rule rather than a guessed meter.
func (p Price) automatic() bool { return p.Scheme == "" || p.Scheme == "auto" }

func (p *Price) normalizeMeter() error {
	if p.automatic() {
		if p.Version != 0 && (p.Scheme == "" || p.Version != 1) {
			return errors.New("invalid automatic meter version")
		}
		p.Scheme, p.Version = "auto", 1
	} else if p.Version <= 0 {
		return errors.New("manual meter requires a positive meter_scheme_version")
	}
	return nil
}

// Cards exist only during compilation. The same rates can be bound to different
// execution meters and ingress protocols without re-compiling per candidate.
type priceCard struct {
	key      string
	spec     Price
	manual   *pricing.Plan
	compiled map[string]*pricing.Plan
	schemas  map[string]string
}

func (c *priceCard) compile(schema metering.Scheme) (*pricing.Plan, error) {
	if c.manual != nil {
		return c.manual, nil
	}
	id := schemeKey(schema.ID, schema.Version)
	if plan := c.compiled[id]; plan != nil {
		if plan.SchemaDigest() != pricing.MeterDigest(schema) {
			return nil, fmt.Errorf("conflicting definitions of %s", id)
		}
		return plan, nil
	}
	p := c.spec
	plan, err := pricing.Compile(pricing.Spec{Key: c.key, Currency: p.Currency, Scheme: schema.ID, Version: schema.Version, Rates: p.Rates, Tiering: p.Tiering}, schema)
	if err != nil {
		return nil, fmt.Errorf("%s (%s): %w", c.key, id, err)
	}
	c.compiled[id] = plan
	key := c.key
	if p.automatic() {
		key = fmt.Sprintf("auto:%q:%s", c.key, id)
	}
	c.schemas[key] = plan.SchemaDigest()
	return plan, nil
}

var tokenIngress = [...]protocol.ID{"chat", "responses", "messages", "gemini"}

// The client protocol selects the sale meter before any upstream selection.
// A manual price remains pinned even when the protocol bridge is in use.
type salePlans map[protocol.ID]*pricing.Plan

func (c *priceCard) sales() (salePlans, error) {
	if c.manual != nil {
		return salePlans{"": c.manual}, nil
	}
	sales := salePlans{}
	for _, id := range tokenIngress {
		card, err := c.compile(generation.TokenMeter(id))
		if err != nil {
			return nil, fmt.Errorf("%s ingress: %w; use a manual sale meter for protocol-specific conditions", id, err)
		}
		sales[id] = card
	}
	return sales, nil
}

func (sales salePlans) bind(b *Binding) error {
	if manual := sales[""]; manual != nil {
		bound, err := b.prices.WithCharge(manual)
		if err != nil {
			return err
		}
		b.prices = bound
		return nil
	}
	for _, endpoint := range b.profile.Endpoints {
		if !bridge.Standard(endpoint.Interface) {
			return fmt.Errorf("specify a manual sale meter for %s", endpoint.Protocol)
		}
	}
	b.ingressPrices = make(map[protocol.ID]pricing.Binding, len(sales))
	for _, id := range tokenIngress {
		bound, err := b.prices.WithCharge(sales[id])
		if err != nil {
			return fmt.Errorf("%s ingress: %w", id, err)
		}
		b.ingressPrices[id] = bound
	}
	return nil
}

// Even unreferenced or disabled cards must have a complete rate table. This
// check does not bind a future execution endpoint to either standard protocol.
func (c *priceCard) validateUnused() error {
	if len(c.compiled) != 0 {
		return nil
	}
	var failures []error
	for _, id := range []protocol.ID{"chat", "messages"} {
		_, err := c.compile(generation.TokenMeter(id))
		if err == nil {
			return nil
		}
		failures = append(failures, err)
	}
	return fmt.Errorf("%s: no valid standard token price; bind a meter for non-standard usage: %w", c.key, errors.Join(failures...))
}
