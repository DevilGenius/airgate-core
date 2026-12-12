package routingbundle

import "github.com/DevilGenius/airgate-sdk/metering"

// Share fixtures with external repository tests without exporting test-only
// methods on production snapshots or coupling the domain to a SQL driver.
func PublicationFixture() Catalog                    { return fixture() }
func FixtureValidation() Validation                  { return testValidation{} }
func FixtureWithSchema(s metering.Scheme) Validation { return schemaValidation{schema: s} }
