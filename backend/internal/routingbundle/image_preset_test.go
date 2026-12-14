package routingbundle

import (
	"testing"

	"github.com/DevilGenius/airgate-sdk/execution"
	"github.com/DevilGenius/airgate-sdk/metering"
	"github.com/DevilGenius/airgate-sdk/protocol"
)

func TestImagePricePresetRegistersGenerationAndEdit(t *testing.T) {
	for _, account := range []struct{ template, kind string }{{"api_key", "apikey"}, {"oauth", "oauth"}} {
		t.Run(account.template, func(t *testing.T) {
			testImagePricePreset(t, account.template, account.kind)
		})
	}
}

func testImagePricePreset(t *testing.T, templateID, kind string) {
	const scheme = "openai.images.outputs"
	catalog, err := DecodeCatalog([]byte(`{
		"bundle_id":1,
		"models":[{"key":"image-upstream","enabled":true,"pricing":{
			"currency":"USD","meter_scheme":"openai.images.outputs","meter_scheme_version":1,
			"rates":[{"dimension":"output_images","amount":"0.04","per":"1"}]}}],
		"requests":[{"key":"image-alias","price_model":"image-upstream","layers":[{"max_attempts":1,"routes":[{
			"pool":"default","model":"image-upstream","platform":"openai","execution_template":"` + templateID + `","protocol":"images"}]}]}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	paths := map[string]protocol.Operation{"/v1/images/generations": "image.generate", "/v1/images/edits": "image.edit"}
	template := execution.Template{ID: templateID, AccountType: kind}
	for path, operation := range paths {
		template.Interfaces = append(template.Interfaces, execution.Endpoint{
			Interface: protocol.Interface{Protocol: "images", Operation: operation, Transport: "http"},
			HTTPPaths: []string{path}, MeterScheme: scheme, MeterVersion: 1,
		})
	}
	discovery, err := NewDiscovery(map[string]execution.Description{"openai": {
		ContractVersion: execution.ContractVersion, Templates: []execution.Template{template},
		MeterSchemes: []metering.Scheme{{ID: scheme, Version: 1, Dimensions: []string{metering.OutputImages},
			Observations: append(metering.TokenDimensions(), "input_text_tokens", metering.InputImageTokens, "image_size")}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := Compile(catalog, discovery)
	if err != nil {
		t.Fatal(err)
	}
	for path, operation := range paths {
		iface, ok := snapshot.NativeHTTP(path)
		if !ok || iface.Protocol != "images" || iface.Operation != operation {
			t.Fatalf("missing image endpoint %s: %+v", path, iface)
		}
		plan, err := snapshot.Resolve(Request{Model: "image-alias", Path: path, Method: "POST", Protocol: iface.Protocol, Operation: operation})
		if err != nil || len(plan.Candidates) != 1 || plan.Candidates[0].AccountType() != kind || plan.Candidates[0].UpstreamModel != "image-upstream" {
			t.Fatalf("image alias not resolved for %s: %+v %v", path, plan, err)
		}
		cost, err := plan.Calculate(0, metering.Measurement{Scheme: scheme, Version: 1, Complete: true,
			Items: []metering.Item{{Dimensions: map[string]string{metering.OutputImages: "2"},
				Attributes: map[string]string{"input": "2", "output": "3512", "input_text_tokens": "2", metering.InputImageTokens: "0", "image_size": "1024x1024"}}}})
		if err != nil || cost.Charge.Amount.RatString() != "2/25" || cost.Actual.Amount.RatString() != "2/25" {
			t.Fatalf("price of two outputs on %s: %+v %v", path, cost, err)
		}
	}
}
