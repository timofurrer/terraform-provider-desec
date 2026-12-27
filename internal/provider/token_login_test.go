// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

// TestAccTokenDataSources_loginAndOverride uses the fake server only, because
// clients can't create such tokens.
func TestAccTokenDataSources_loginAndOverride(t *testing.T) {
	srv, _, factories := newReadCacheEnv(t)
	mfa, user := true, "alice@example.com"
	srv.AddToken(api.Token{ID: "login", MFA: &mfa, AllowedSubnets: []string{}})
	srv.AddToken(api.Token{ID: "override", UserOverride: &user, AllowedSubnets: []string{}})

	null := knownvalue.Null()
	expect := func(address, attribute string, want knownvalue.Check) statecheck.StateCheck {
		return statecheck.ExpectKnownValue(address, tfjsonpath.New(attribute), want)
	}
	output := func(name string, want ...string) statecheck.StateCheck {
		var checks []knownvalue.Check
		for _, id := range want {
			checks = append(checks, knownvalue.StringExact(id))
		}
		return statecheck.ExpectKnownOutputValue(name, knownvalue.ListExact(checks))
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: readCacheProviderConfig(srv) + `
data "desec_token" "login" {
  id = "login"
}

data "desec_token" "override" {
  id = "override"
}

data "desec_tokens" "all" {}

output "login" {
  value = [for t in data.desec_tokens.all.tokens : t.id if t.mfa != null]
}

output "override" {
  value = [for t in data.desec_tokens.all.tokens : t.id if t.user_override == "alice@example.com"]
}
`,
				ConfigStateChecks: []statecheck.StateCheck{
					expect("data.desec_token.login", "mfa", knownvalue.Bool(true)),
					expect("data.desec_token.login", "user_override", null),
					expect("data.desec_token.override", "mfa", null),
					expect("data.desec_token.override", "user_override", knownvalue.StringExact(user)),
					output("login", "login"),
					output("override", "override"),
				},
			},
		},
	})
}
