// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestAccAccountDataSource(t *testing.T) {
	providerConfig, factories := newTestAccEnv(t)

	var checks []statecheck.StateCheck
	for _, name := range []string{
		"id", "email", "created", "limit_domains", "domains_under_management", "secure_domains", "outreach_preference",
	} {
		checks = append(checks, statecheck.ExpectKnownValue("data.desec_account.test", tfjsonpath.New(name), knownvalue.NotNull()))
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config:            providerConfig + "\ndata \"desec_account\" \"test\" {}\n",
				ConfigStateChecks: checks,
			},
		},
	})
}

func TestAccAccountDataSource_forbidden(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"detail":"You do not have permission to perform this action."}`, http.StatusForbidden)
	}))
	defer srv.Close()
	_, _, factories := newReadCacheEnv(t)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config:      "provider \"desec\" {\n  api_token = \"t\"\n  api_url = \"" + srv.URL + "\"\n}\ndata \"desec_account\" \"test\" {}\n",
				ExpectError: regexp.MustCompile("perm_manage_tokens"),
			},
		},
	})
}
