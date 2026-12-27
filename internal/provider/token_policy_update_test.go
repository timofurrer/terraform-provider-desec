// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// TestAccTokenPolicyResource_scopeUpdate verifies that the scope is updated in
// place whenever deSEC allows it, and that the policy is replaced otherwise.
func TestAccTokenPolicyResource_scopeUpdate(t *testing.T) {
	providerConfig, factories := newTestAccEnv(t)

	// The second policy depends on the first one, so that both are destroyed
	// before one of them is created if they swap their scopes.
	config := func(scope1, scope2 string) string {
		return fmt.Sprintf(`%s
resource "desec_token" "test" {
  name = "scope-update"
}

resource "desec_token_policy" "default" {
  token_id = desec_token.test.id
}

resource "desec_token_policy" "first" {
  token_id   = desec_token.test.id
  perm_write = true
  %s
  depends_on = [desec_token_policy.default]
}

resource "desec_token_policy" "second" {
  token_id = desec_token.test.id
  %s
  depends_on = [desec_token_policy.first]
}
`, providerConfig, scope1, scope2)
	}
	const (
		wwwA    = `subname = "www"` + "\n" + `type = "A"`
		wwwAAAA = `subname = "www"` + "\n" + `type = "AAAA"`
		wwwAny  = `subname = "www"`
		apexA   = `subname = ""` + "\n" + `type = "A"`
	)
	step := func(scope1, scope2 string, first, second plancheck.ResourceActionType, checks ...statecheck.StateCheck) resource.TestStep {
		return resource.TestStep{
			Config: config(scope1, scope2),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("desec_token_policy.first", first),
				plancheck.ExpectResourceAction("desec_token_policy.second", second),
			}},
			ConfigStateChecks: checks,
		}
	}
	const (
		create  = plancheck.ResourceActionCreate
		noop    = plancheck.ResourceActionNoop
		update  = plancheck.ResourceActionUpdate
		replace = plancheck.ResourceActionDestroyBeforeCreate
	)
	sameID := statecheck.CompareValue(compare.ValuesSame())
	id := func() statecheck.StateCheck {
		return sameID.AddStateValue("desec_token_policy.first", tfjsonpath.New("id"))
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			step(wwwA, wwwAAAA, create, create, id()),
			step(apexA, wwwAAAA, update, noop, id()),
			step(wwwAny, wwwAAAA, update, noop, id()),
			// The scope of the other policy is not available yet.
			step(wwwAAAA, wwwAny, replace, replace),
		},
	})
}

// TestAccTokenPolicyResource_defaultToSpecific verifies that a default policy
// is replaced instead of updated, which deSEC rejects.
func TestAccTokenPolicyResource_defaultToSpecific(t *testing.T) {
	providerConfig, factories := newTestAccEnv(t)
	config := func(scope string) string {
		return fmt.Sprintf(`%s
resource "desec_token" "test" {
  name = "default-to-specific"
}

resource "desec_token_policy" "test" {
  token_id = desec_token.test.id
  %s
}
`, providerConfig, scope)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("")},
			{
				Config:             config(`type = "A"`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("desec_token_policy.test", plancheck.ResourceActionDestroyBeforeCreate),
				}},
			},
		},
	})
}
