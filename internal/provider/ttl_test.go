// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccTTL_max verifies that a TTL above one day is rejected during plan.
func TestAccTTL_max(t *testing.T) {
	providerConfig, factories := newTestAccEnv(t)
	domain := testAccDomainName(t, "ttl")
	config := func(body string) string {
		return fmt.Sprintf("%s\nresource \"desec_domain\" \"test\" {\n  name = %q\n}\n%s", providerConfig, domain, body)
	}
	rrset := func(ttl int) string {
		return config(fmt.Sprintf(`
resource "desec_rrset" "test" {
  domain  = desec_domain.test.name
  subname = "a"
  type    = "A"
  ttl     = %d
  rdata   = ["192.0.2.1"]
}
`, ttl))
	}
	records := func(attribute string) string {
		return config("resource \"desec_records\" \"test\" {\n  domain = desec_domain.test.name\n  " + attribute + "\n}\n")
	}
	tooHigh := func(config, message string) resource.TestStep {
		return resource.TestStep{Config: config, PlanOnly: true, ExpectError: regexp.MustCompile(message)}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			tooHigh(rrset(86401), "at most 86400"),
			tooHigh(records(`rrsets = [{ subname = "a", type = "A", ttl = 86401, rdata = ["192.0.2.1"] }]`), "at most 86400"),
			tooHigh(records(`zonefile = "a 172800 IN A 192.0.2.1\n"`), "Invalid TTL"),
			{Config: rrset(86400)},
			// The TTL of ignored records doesn't matter.
			{Config: records(`zonefile = "@ 172800 IN NS ns.example.net.\nb 86400 IN A 192.0.2.1\n"`)},
		},
	})
}
