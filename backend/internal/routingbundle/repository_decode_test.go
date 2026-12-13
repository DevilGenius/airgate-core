package routingbundle

import (
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"
)

func TestRemovedPriceParametersAreRejected(t *testing.T) {
	var catalog Catalog
	err := decodeStrict([]byte(`{"models":[{"key":"m","pricing":{"parameters":{}}}]}`), &catalog)
	if !errors.Is(err, json.ErrUnknownName) || !strings.Contains(err.Error(), `"parameters"`) {
		t.Fatalf("removed price field was not rejected: %v", err)
	}
}
