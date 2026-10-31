package routingbundle

import (
	"strings"
	"testing"
)

func TestRemovedPriceParametersAreRejected(t *testing.T) {
	var catalog Catalog
	err := decodeStrict([]byte(`{"prices":[{"key":"p","parameters":{}}]}`), &catalog)
	if err == nil || !strings.Contains(err.Error(), `unknown field "parameters"`) {
		t.Fatalf("removed price field was not rejected: %v", err)
	}
}
