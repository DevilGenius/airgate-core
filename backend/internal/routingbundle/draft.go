package routingbundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

type DraftError struct{ Err error }

func (e *DraftError) Error() string { return e.Err.Error() }
func (e *DraftError) Unwrap() error { return e.Err }

func ValidateDraft(payload json.RawMessage, actor string) error {
	if len(payload) > 16<<20 || actor == "" {
		return &DraftError{errors.New("draft exceeds 16 MiB or actor is missing")}
	}
	_, err := DecodeCatalog(payload)
	return err
}

func DecodeCatalog(payload json.RawMessage) (Catalog, error) {
	var catalog Catalog
	if err := decodeStrict(payload, &catalog); err != nil {
		return Catalog{}, &DraftError{err}
	}
	if catalog.Requests == nil {
		return Catalog{}, &DraftError{errors.New("requests array is required")}
	}
	for i := range catalog.Models {
		m := &catalog.Models[i]
		if err := m.Pricing.normalizeMeter(); err != nil {
			return Catalog{}, &DraftError{fmt.Errorf("models.%s.pricing: %w", m.Key, err)}
		}
	}
	for _, target := range catalog.Targets {
		if p := target.ActualPricing; p != nil {
			if err := p.normalizeMeter(); err != nil {
				return Catalog{}, &DraftError{fmt.Errorf("targets.%s.actual_pricing: %w", target.Key, err)}
			}
		}
	}
	for _, request := range catalog.Requests {
		if p := request.Pricing; p != nil {
			if err := p.normalizeMeter(); err != nil {
				return Catalog{}, &DraftError{fmt.Errorf("requests.%s.pricing: %w", request.Key, err)}
			}
		}
		if request.CredentialTypes != nil && len(request.CredentialTypes) == 0 {
			return Catalog{}, &DraftError{errors.New("credential_types must be omitted or non-empty")}
		}
	}
	return catalog, nil
}

func decodeStrict(data []byte, destination any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(destination); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

type Draft struct {
	ID           int64           `json:"id"`
	BaseBundleID *int64          `json:"base_bundle_id"`
	Revision     int64           `json:"revision"`
	State        string          `json:"state"`
	Title        string          `json:"title"`
	Payload      json.RawMessage `json:"payload"`
}

type DraftSummary struct {
	VersionID        int64     `json:"-"`
	ValidationStatus string    `json:"validation_status,omitempty"`
	ValidationError  string    `json:"validation_error,omitempty"`
	ID               int64     `json:"id"`
	BaseBundleID     *int64    `json:"base_bundle_id"`
	Revision         int64     `json:"revision"`
	State            string    `json:"state"`
	Title            string    `json:"title"`
	UpdatedAt        time.Time `json:"updated_at"`
}
