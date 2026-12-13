package routingbundle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

type DraftError struct{ Err error }

func (e *DraftError) Error() string { return e.Err.Error() }
func (e *DraftError) Unwrap() error { return e.Err }

func ValidateDraft(title string, payload json.RawMessage, actor string) error {
	if strings.TrimSpace(title) == "" {
		return &DraftError{errors.New("configuration title required")}
	}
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
	for route := range catalog.Routes() {
		if route.ExecutionTemplate != "" && !validExecutionTemplate(route.ExecutionTemplate) {
			return Catalog{}, &DraftError{fmt.Errorf("route %q: execution_template must be api_key or oauth", route.Key)}
		}
		if p := route.ActualPricing; p != nil {
			if err := p.normalizeMeter(); err != nil {
				return Catalog{}, &DraftError{fmt.Errorf("route %s.actual_pricing: %w", route.Key, err)}
			}
		}
		if err := route.assignID(); err != nil {
			return Catalog{}, &DraftError{err}
		}
	}
	for _, request := range catalog.Requests {
		if request.Layers == nil {
			return Catalog{}, &DraftError{fmt.Errorf("requests.%s.layers array is required", request.Key)}
		}
		for index, layer := range request.Layers {
			if layer.Routes == nil {
				return Catalog{}, &DraftError{fmt.Errorf("requests.%s.layers[%d].routes array is required", request.Key, index)}
			}
		}
		if p := request.Pricing; p != nil {
			if err := p.normalizeMeter(); err != nil {
				return Catalog{}, &DraftError{fmt.Errorf("requests.%s.pricing: %w", request.Key, err)}
			}
		}
	}
	return catalog, nil
}

var poolKey = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func ValidPool(key string) bool { return poolKey.MatchString(key) }

// JSON authors may omit IDs. Persist the generated value with the published
// source. Reordering never changes identity or creates a second draw.
func (r *Route) assignID() error {
	if r.Key == "" {
		h, _, err := digest([]string{r.Platform, r.ExecutionTemplate, r.Pool, r.Model, r.UpstreamModel, string(r.Protocol)})
		if err != nil {
			return err
		}
		r.Key = "r-" + h[:24]
	}
	return nil
}

func validExecutionTemplate(template string) bool {
	return template == "api_key" || template == "oauth"
}

func (r *Route) normalize() error {
	if !validExecutionTemplate(r.ExecutionTemplate) {
		return errors.New("execution_template must be api_key or oauth")
	}
	if err := r.assignID(); err != nil {
		return err
	}
	if !ValidPool(r.Pool) {
		return errors.New("invalid pool key")
	}
	if r.UpstreamModel == "" {
		r.UpstreamModel = r.Model
	}
	if r.Protocol == "" {
		r.Protocol = "auto"
	}
	if len(r.Key) > 128 || strings.TrimSpace(r.Key) != r.Key || strings.Contains(r.Key, ":") || !validKey(r.Platform) || strings.TrimSpace(r.UpstreamModel) != r.UpstreamModel || EffortLevel(r.MaxEffort) < 0 {
		return errors.New("invalid route id, platform, upstream model or max effort")
	}
	return nil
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
