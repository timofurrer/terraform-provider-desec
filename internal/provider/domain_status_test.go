// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

func TestDomainStatusToObject_missing(t *testing.T) {
	obj, diags := domainStatusToObject(t.Context(), nil)
	if diags.HasError() || !obj.IsNull() {
		t.Errorf("got %s (%v), want null", obj, diags)
	}
}

// TestAccDomainStatus uses the fake server only, because the real API decides
// itself when to check a domain, and never checks those under dedyn.io.
func TestAccDomainStatus(t *testing.T) {
	srv, _, factories := newReadCacheEnv(t)
	config := readCacheProviderConfig(srv) + fmt.Sprintf(`
resource "desec_domain" "test" {
  name = %q
}

data "desec_domain" "test" {
  name = desec_domain.test.name
}

data "desec_domains" "test" {
  owns_qname = desec_domain.test.name
}

data "desec_account" "test" {
  depends_on = [desec_domain.test]
}
`, "example.com")
	checks := func(secureDomains int64, want map[string]knownvalue.Check) []statecheck.StateCheck {
		status := knownvalue.ObjectExact(want)
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.desec_domain.test", tfjsonpath.New("status"), status),
			statecheck.ExpectKnownValue("data.desec_domains.test", tfjsonpath.New("domains").AtSliceIndex(0).AtMapKey("status"), status),
			statecheck.ExpectKnownValue("data.desec_account.test", tfjsonpath.New("secure_domains"), knownvalue.Int64Exact(secureDomains)),
		}
	}
	checked, nsStatus, security := "2026-12-27T08:12:03.081274Z", "correctly_delegated", "secure"

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: checks(0, map[string]knownvalue.Check{
					"checked":           knownvalue.Null(),
					"nameserver_status": knownvalue.Null(),
					"nameservers":       knownvalue.ListSizeExact(0),
					"secure_since":      knownvalue.Null(),
					"security_status":   knownvalue.Null(),
				}),
			},
			{
				PreConfig: func() {
					srv.SetDomainStatus("example.com", api.DomainStatus{
						Checked:          &checked,
						NameserverStatus: &nsStatus,
						Nameservers:      []string{"ns1.desec.io.", "ns2.desec.org."},
						SecureSince:      &checked,
						SecurityStatus:   &security,
					})
				},
				Config: config,
				ConfigStateChecks: checks(1, map[string]knownvalue.Check{
					"checked":           knownvalue.StringExact(checked),
					"nameserver_status": knownvalue.StringExact(nsStatus),
					"nameservers": knownvalue.ListExact([]knownvalue.Check{
						knownvalue.StringExact("ns1.desec.io."), knownvalue.StringExact("ns2.desec.org."),
					}),
					"secure_since":    knownvalue.StringExact(checked),
					"security_status": knownvalue.StringExact(security),
				}),
			},
		},
	})
}
