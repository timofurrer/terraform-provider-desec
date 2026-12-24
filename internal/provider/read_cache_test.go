// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
	"github.com/timofurrer/terraform-provider-desec/internal/api/fake"
)

// The tests in this file count requests, so they always use the fake server.

func newReadCacheEnv(t *testing.T) (*fake.Server, *api.Client, map[string]func() (tfprotov6.ProviderServer, error)) {
	t.Helper()
	srv := fake.NewServer()
	t.Cleanup(srv.Close)
	return srv, api.NewClient(srv.URL(), srv.Token()), map[string]func() (tfprotov6.ProviderServer, error){
		"desec": providerserver.NewProtocol6WithError(New("test")()),
	}
}

// readCacheProviderConfig returns a provider block. The extra lines go into it.
func readCacheProviderConfig(srv *fake.Server, extra ...string) string {
	return fmt.Sprintf("provider \"desec\" {\n  api_token = %q\n  api_url = %q\n  %s\n}\n", srv.Token(), srv.URL(), strings.Join(extra, "\n  "))
}

// readCacheRecordsConfig declares two domains with n RRsets each.
func readCacheRecordsConfig(n int, address string) string {
	return fmt.Sprintf(`
resource "desec_domain" "test" {
  count = 2
  name  = ["one.example.com", "two.example.com"][count.index]
}

resource "desec_rrset" "test" {
  count = 2 * %d

  domain  = desec_domain.test[count.index %% 2].name
  subname = "host-${floor(count.index / 2)}"
  type    = "A"
  ttl     = 3600
  rdata   = [%q]
}
`, n, address)
}

// countRRsetReads returns the number of requests that list RRsets and the number
// of requests that read a single RRset.
func countRRsetReads(srv *fake.Server) (lists, singles int) {
	for _, r := range srv.Requests() {
		if path, ok := strings.CutPrefix(r, "GET /domains/"); ok {
			if _, rrset, ok := strings.Cut(path, "/rrsets/"); ok {
				if rrset == "" || strings.HasPrefix(rrset, "?") {
					lists++
				} else {
					singles++
				}
			}
		}
	}
	return lists, singles
}

func TestAccReadCache_refreshRequests(t *testing.T) {
	const n = 15 // per domain

	tests := []struct {
		name           string
		setting        string
		lists, singles int
	}{
		{"default", "", 0, 2 * n},
		{"disabled", "read_cache = false", 0, 2 * n},
		{"enabled", "read_cache = true", 2, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _, factories := newReadCacheEnv(t)
			config := readCacheProviderConfig(srv, tt.setting) + readCacheRecordsConfig(n, "192.0.2.1")

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig:    srv.ResetRequests,
						RefreshState: true,
						Check: func(_ *terraform.State) error {
							lists, singles := countRRsetReads(srv)
							// The test framework may refresh more than once per step.
							if lists*tt.singles != singles*tt.lists || lists+singles == 0 || (lists+singles)%(tt.lists+tt.singles) != 0 {
								return fmt.Errorf("got %d lists and %d single reads, want a multiple of %d and %d", lists, singles, tt.lists, tt.singles)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

// Tokens are listed once, and policies once per token.
func TestAccReadCache_refreshTokenRequests(t *testing.T) {
	const tokens, policies = 2, 4 // policies per token, including the default policy

	for _, readCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("read_cache=%t", readCache), func(t *testing.T) {
			srv, _, factories := newReadCacheEnv(t)
			config := readCacheProviderConfig(srv, fmt.Sprintf("read_cache = %t", readCache)) + fmt.Sprintf(`
resource "desec_token" "test" {
  count = %[1]d
  name  = "token-${count.index}"
}

resource "desec_token_policy" "default" {
  count    = %[1]d
  token_id = desec_token.test[count.index].id
}

resource "desec_token_policy" "test" {
  count      = %[1]d * %[2]d
  token_id   = desec_token.test[count.index %% %[1]d].id
  subname    = "host-${count.index}"
  type       = "A"
  perm_write = true

  depends_on = [desec_token_policy.default]
}
`, tokens, policies-1)

			want := map[string]int{"token": tokens, "policy": tokens * policies}
			if readCache {
				want = map[string]int{"token list": 1, "policy list": tokens}
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig:    srv.ResetRequests,
						RefreshState: true,
						Check: func(_ *terraform.State) error {
							got := map[string]int{}
							for _, r := range srv.Requests() {
								switch path := strings.TrimPrefix(r, "GET /auth/tokens/"); {
								case path == r:
									return fmt.Errorf("unexpected request %q", r)
								case path == "":
									got["token list"]++
								case strings.HasSuffix(path, "/policies/rrsets/"):
									got["policy list"]++
								case strings.Contains(path, "/policies/rrsets/"):
									got["policy"]++
								default:
									got["token"]++
								}
							}
							// The test framework may refresh more than once per step.
							refreshes := max(got["token"]/tokens, got["token list"])
							for kind := range want {
								want[kind] *= refreshes
							}
							if refreshes == 0 || !maps.Equal(got, want) {
								return fmt.Errorf("got %v in %d refreshes, want %v", got, refreshes, want)
							}
							return nil
						},
					},
				},
			})
		})
	}
}

// Changes made outside of Terraform are found in the next run.
func TestAccReadCache_drift(t *testing.T) {
	srv, client, factories := newReadCacheEnv(t)
	config := readCacheProviderConfig(srv, "read_cache = true") + readCacheRecordsConfig(2, "192.0.2.1")
	const domain, address = "one.example.com", "desec_rrset.test[0]"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					if _, err := client.UpdateRRset(t.Context(), domain, "host-0", "A", api.UpdateRRsetOptions{TTL: 3600, Records: []string{"192.0.2.9"}}); err != nil {
						t.Fatal(err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate),
				}},
			},
			{
				PreConfig: func() {
					if err := client.DeleteRRset(t.Context(), domain, "host-0", "A"); err != nil {
						t.Fatal(err)
					}
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionCreate),
				}},
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// A data source that is read during apply, after the resource it depends on was
// changed in the same apply, must return the new value.
func TestAccReadCache_readAfterWriteInOneApply(t *testing.T) {
	srv, _, factories := newReadCacheEnv(t)
	config := func(address string) string {
		return readCacheProviderConfig(srv, "read_cache = true") + readCacheRecordsConfig(2, address) + `
data "desec_rrsets" "early" {
  domain = desec_domain.test[0].name
}

data "desec_rrset" "late" {
  domain  = "one.example.com"
  subname = "host-0"
  type    = "A"

  depends_on = [desec_rrset.test, data.desec_rrsets.early]
}
`
	}
	expect := func(address string) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue("data.desec_rrset.late", tfjsonpath.New("rdata"), knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(address)})),
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("192.0.2.1"), ConfigStateChecks: expect("192.0.2.1")},
			{Config: config("192.0.2.2"), ConfigStateChecks: expect("192.0.2.2")},
		},
	})
}

// desec_records in exclusive mode deletes whatever isn't declared. It has to find
// out what that is from the API, even if the domain was listed earlier in the run.
func TestAccReadCache_exclusiveRecords(t *testing.T) {
	srv, client, factories := newReadCacheEnv(t)
	config := func(address string) string {
		return readCacheProviderConfig(srv, "read_cache = true") + fmt.Sprintf(`
resource "desec_domain" "test" {
  name = "one.example.com"
}

resource "desec_records" "test" {
  domain    = desec_domain.test.name
  exclusive = true
  rrsets    = [{ subname = "www", type = "A", ttl = 3600, rdata = [%q] }]
}
`, address)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config("192.0.2.1")},
			{
				PreConfig: func() {
					if _, err := client.CreateRRset(t.Context(), "one.example.com", api.CreateRRsetOptions{Subname: "stray", Type: "A", TTL: 3600, Records: []string{"192.0.2.1"}}); err != nil {
						t.Fatal(err)
					}
				},
				Config: config("192.0.2.2"),
				Check: func(_ *terraform.State) error {
					if _, err := client.GetRRset(t.Context(), "one.example.com", "stray", "A"); !api.IsNotFound(err) {
						return fmt.Errorf("the undeclared RRset still exists: %v", err)
					}
					return nil
				},
			},
		},
	})
}

// TestAccReadCache_parallelism runs the compiled provider like users do, as a
// plugin process of its own started by the Terraform CLI, to prove that the number
// of requests doesn't depend on -parallelism. The other acceptance tests can't,
// because they serve the provider from within the test process.
func TestAccReadCache_parallelism(t *testing.T) {
	if os.Getenv(resource.EnvTfAcc) == "" {
		t.Skipf("set %s to run acceptance tests", resource.EnvTfAcc)
	}
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script to count provider processes")
	}
	terraformPath := os.Getenv("TF_ACC_TERRAFORM_PATH")
	if terraformPath == "" {
		var err error
		if terraformPath, err = exec.LookPath("terraform"); err != nil {
			t.Skip("terraform not found in PATH")
		}
	}

	// Terraform starts a wrapper that logs every start of the provider.
	binDir := t.TempDir()
	binary := filepath.Join(t.TempDir(), "provider")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "../..").CombinedOutput(); err != nil {
		t.Fatalf("building the provider: %v\n%s", err, out)
	}
	wrapper := fmt.Sprintf("#!/bin/sh\necho started >> %q\nexec %q \"$@\"\n", filepath.Join(binDir, "starts"), binary)
	if err := os.WriteFile(filepath.Join(binDir, "terraform-provider-desec"), []byte(wrapper), 0o700); err != nil { //nolint:gosec
		t.Fatal(err)
	}
	cliConfig := filepath.Join(t.TempDir(), "terraformrc")
	if err := os.WriteFile(cliConfig, fmt.Appendf(nil, `
provider_installation {
  dev_overrides {
    "registry.terraform.io/timofurrer/desec" = %[1]q
    "registry.opentofu.org/timofurrer/desec" = %[1]q
  }
}
`, binDir), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := fake.NewServer()
	t.Cleanup(srv.Close)
	const n = 60 // per domain
	workDir := t.TempDir()
	writeConfig := func(readCache bool) {
		config := `terraform {
  required_providers {
    desec = { source = "timofurrer/desec" }
  }
}
` + readCacheProviderConfig(srv, fmt.Sprintf("read_cache = %t", readCache)) + readCacheRecordsConfig(n, "192.0.2.1")
		if err := os.WriteFile(filepath.Join(workDir, "main.tf"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), terraformPath, args...)
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+cliConfig)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("terraform %v: %v\n%s", args, err, out)
		}
	}
	starts := func() int {
		log, err := os.ReadFile(filepath.Join(binDir, "starts"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(log), "started")
	}

	writeConfig(true)
	run("apply", "-auto-approve", "-input=false")

	startsPerPlan := 0
	for _, readCache := range []bool{false, true} {
		writeConfig(readCache)
		for _, parallelism := range []int{1, 5, 10, 50} {
			srv.ResetRequests()
			before := starts()
			// -detailed-exitcode fails if the plan isn't empty.
			run("plan", "-detailed-exitcode", "-input=false", fmt.Sprintf("-parallelism=%d", parallelism))

			lists, singles := countRRsetReads(srv)
			wantLists, wantSingles := 0, 2*n
			if readCache {
				wantLists, wantSingles = 2, 0
			}
			if lists != wantLists || singles != wantSingles {
				t.Errorf("read_cache=%t -parallelism=%d: got %d lists and %d single reads, want %d and %d",
					readCache, parallelism, lists, singles, wantLists, wantSingles)
			}
			started := starts() - before
			if startsPerPlan == 0 {
				startsPerPlan = started
			}
			if started != startsPerPlan {
				t.Errorf("-parallelism=%d started the provider %d times instead of %d times", parallelism, started, startsPerPlan)
			}
			t.Logf("read_cache=%t -parallelism=%d: %d requests in total, provider started %d times",
				readCache, parallelism, len(srv.Requests()), started)
		}
	}
}
