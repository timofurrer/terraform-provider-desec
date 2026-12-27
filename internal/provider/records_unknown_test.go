// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// TestAccRecordsResource_unknownValues verifies that every part of zonefile and
// rrsets may be unknown during plan, both on create and on update (issue #5).
func TestAccRecordsResource_unknownValues(t *testing.T) {
	// terraform_data.x.output is unknown until x is created or its input changes.
	cases := map[string]string{
		"whole zonefile":                     `zonefile = terraform_data.x.output.zone`,
		"part of zonefile":                   `zonefile = "a 3600 IN A ${terraform_data.x.output.ip}\n"`,
		"whole rrsets":                       `rrsets = terraform_data.x.output.sets`,
		"one element":                        `rrsets = [terraform_data.x.output.sets[0]]`,
		"known and unknown elements":         `rrsets = [terraform_data.x.output.sets[0], { subname = "z", type = "A", ttl = 3600, rdata = ["192.0.2.9"] }]`,
		"rdata value":                        `rrsets = [{ subname = "a", type = "A", ttl = 3600, rdata = [terraform_data.x.output.ip] }]`,
		"whole rdata":                        `rrsets = [{ subname = "a", type = "A", ttl = 3600, rdata = terraform_data.x.output.ips }]`,
		"subname":                            `rrsets = [{ subname = terraform_data.x.output.name, type = "A", ttl = 3600, rdata = ["192.0.2.1"] }]`,
		"type and ttl":                       `rrsets = [{ subname = "a", type = terraform_data.x.output.type, ttl = terraform_data.x.output.ttl, rdata = ["192.0.2.1"] }]`,
		"rdata of several elements":          `rrsets = [for n in ["a", "b"] : { subname = n, type = "A", ttl = 3600, rdata = [terraform_data.x.output.ip] }]`,
		"subname of several elements":        `rrsets = [for n in ["a", "b"] : { subname = "${n}${terraform_data.x.output.name}", type = "A", ttl = 3600, rdata = ["192.0.2.1"] }]`,
		"condition":                          `rrsets = terraform_data.x.output.ip == "192.0.2.1" ? [{ subname = "a", type = "A", ttl = 3600, rdata = ["192.0.2.1"] }] : [{ subname = "b", type = "A", ttl = 3600, rdata = ["192.0.2.1"] }]`,
		"subname that was the apex":          `rrsets = [{ subname = terraform_data.x.output.apex, type = "A", ttl = 3600, rdata = ["192.0.2.1"] }]`,
		"zonefile that turns out to be null": `zonefile = terraform_data.x.output.ip == "no" ? "x" : null` + "\n" + `rrsets = [{ subname = "a", type = "A", ttl = 3600, rdata = ["192.0.2.1"] }]`,
	}
	for name, body := range cases {
		for _, exclusive := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/exclusive=%t", name, exclusive), func(t *testing.T) {
				t.Parallel()
				srv, _, factories := newReadCacheEnv(t)
				cfg := func(n int) string {
					return readCacheProviderConfig(srv) + fmt.Sprintf(`
resource "desec_domain" "d" {
  name = "example.com"
}
resource "terraform_data" "x" {
  input = {
    ip = "192.0.2.%[1]d"
    apex = %[1]d == 1 ? "" : "moved"
    ips = ["192.0.2.%[1]d"]
    name = "n%[1]d"
    type = "A"
    ttl = 360%[1]d
    zone = "a 3600 IN A 192.0.2.%[1]d\n"
    sets = [{ subname = "a", type = "A", ttl = 3600, rdata = ["192.0.2.%[1]d"] }]
  }
}
resource "desec_records" "r" {
  domain = desec_domain.d.name
  exclusive = %[2]t
  %[3]s
}
`, n, exclusive, body)
				}
				resource.Test(t, resource.TestCase{
					PreCheck:                 func() { testAccPreCheck(t) },
					ProtoV6ProviderFactories: factories,
					Steps:                    []resource.TestStep{{Config: cfg(1)}, {Config: cfg(2)}},
				})
			})
		}
	}
}

func TestAccRecordsResource_missingAttribute(t *testing.T) {
	providerConfig, factories := newTestAccEnv(t)
	domainName := testAccDomainName(t, "records-missing")

	var steps []resource.TestStep
	for name, rrset := range map[string]string{
		"subname": `{ type = "A", ttl = 3600, rdata = ["192.0.2.1"] }`,
		"type":    `{ subname = "a", ttl = 3600, rdata = ["192.0.2.1"] }`,
		"ttl":     `{ subname = "a", type = "A", rdata = ["192.0.2.1"] }`,
		"rdata":   `{ subname = "a", type = "A", ttl = 3600 }`,
	} {
		steps = append(steps, resource.TestStep{
			Config:      testAccRecordsSetConfig(providerConfig, domainName, rrset),
			ExpectError: regexp.MustCompile(`attribute\s+"` + name + `"\s+of\s+an\s+element`),
		})
	}
	steps = append(steps, resource.TestStep{
		Config:      testAccRecordsSetConfig(providerConfig, domainName, "null"),
		ExpectError: regexp.MustCompile("must not be null"),
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps:                    steps,
	})
}
