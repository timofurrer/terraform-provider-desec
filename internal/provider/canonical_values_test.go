// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

// The expected values are what deSEC's own canonicalization returns.
func TestCanonicalRecord(t *testing.T) {
	hexUpper, hexLower := strings.Repeat("AB", 32), strings.Repeat("ab", 32)
	tests := []struct {
		rrtype, a, b string
		want         bool
	}{
		{"AAAA", "2001:DB8:0:0:0:0:0:1", "2001:db8::1", true},
		{"AAAA", "::ffff:1.2.3.4", "::ffff:102:304", true},
		{"AAAA", "2001:db8::1", "2001:db8::2", false},
		{"CAA", `0 issue letsencrypt.org`, `0 issue "letsencrypt.org"`, true},
		{"HTTPS", `1 . alpn="h3,h2"`, `1 . alpn=h3,h2`, true},
		{"HTTPS", `1 . ipv4hint=192.0.2.1 alpn=h2`, `1 . alpn=h2 ipv4hint=192.0.2.1`, true},
		{"HTTPS", `1 . alpn=h3,h2`, `1 . alpn=h2,h3`, false},
		{"SVCB", `1 a.example. port="443"`, `1 a.example. port=443`, true},
		{"TLSA", "3 1 1 " + hexUpper, "3 1 1 " + hexLower, true},
		{"SSHFP", "4 2 " + hexUpper, "4 2 " + hexLower, true},
		{"DS", "12345 13 2 " + hexUpper, "12345 13 2 " + hexLower, true},
		{"DS", "12345 13 2 " + hexLower, "12346 13 2 " + hexLower, false},
		{"LOC", "52 22 23.000 N 4 53 32.000 E 10.00m", "52 22 23.000 N 4 53 32.000 E 10.00m 1.00m 10000.00m 10.00m", true},
		{"CERT", "PKIX 1 RSASHA256 AQID", "1 1 8 AQID", true},
		// deSEC preserves the case of names.
		{"MX", "10 Mail.example.com.", "10 mail.example.com.", false},
		// Values that can't be parsed are compared literally.
		{"A", "not an address", "not an address", true},
		{"A", "not an address", "neither", false},
		{"A", "192.0.2.1\n. 0 IN A 192.0.2.2", "192.0.2.1", false},
	}
	for _, tt := range tests {
		if got := canonicalRecord(tt.rrtype, tt.a) == canonicalRecord(tt.rrtype, tt.b); got != tt.want {
			t.Errorf("%s: %q and %q: got equal = %t, want %t", tt.rrtype, tt.a, tt.b, got, tt.want)
		}
	}
}

func TestReconcileDuration(t *testing.T) {
	for _, tt := range []struct{ prior, actual, want string }{
		{"24:00:00", "1 00:00:00", "24:00:00"},
		{"86400", "1 00:00:00", "86400"},
		{"90:00", "01:30:00", "90:00"},
		{"1 36:00:00", "2 12:00:00", "1 36:00:00"},
		{"30 00:00:00", "7 00:00:00", "7 00:00:00"},
		{"garbage", "7 00:00:00", "7 00:00:00"},
	} {
		if got := reconcileDuration(types.StringValue(tt.prior), &tt.actual).ValueString(); got != tt.want {
			t.Errorf("reconcileDuration(%q, %q) = %q, want %q", tt.prior, tt.actual, got, tt.want)
		}
	}
	if got := reconcileDuration(types.StringValue("1"), nil); !got.IsNull() {
		t.Errorf("got %s, want null", got)
	}
}

func TestDurationValidator(t *testing.T) {
	for value, valid := range map[string]bool{
		"365 00:00:00": true, "24:00:00": true, "3600": true, "00:00:01.5": true, "365000 00:00:00": true,
		"": false, "30d": false, "P30D": false, "-1": false, "365001 00:00:00": false, "365000 00:00:01": false,
	} {
		var resp validator.StringResponse
		durationValidator{}.ValidateString(t.Context(), validator.StringRequest{ConfigValue: types.StringValue(value)}, &resp)
		if got := !resp.Diagnostics.HasError(); got != valid {
			t.Errorf("%q: got valid = %t, want %t", value, got, valid)
		}
	}
}

func TestDomainNameValidator(t *testing.T) {
	for name, wantErr := range map[string]string{
		"example.com":                    "",
		"foo_bar.example.com":            "",
		"ab--cd.com":                     "",
		"xn--mnchen-3ya.de":              "",
		"example.com.":                   "must not end with a dot",
		"Example.com":                    "must be lowercase",
		"foo..com":                       "labels separated by dots",
		"exa mple.com":                   "labels separated by dots",
		"example.c_m":                    "labels separated by dots",
		"":                               "labels separated by dots",
		strings.Repeat("a.", 95) + "com": "longer than 191",
		"münchen.de":                     "to_punycode",
	} {
		var resp validator.StringResponse
		domainNameValidator{}.ValidateString(t.Context(), validator.StringRequest{ConfigValue: types.StringValue(name)}, &resp)
		got := ""
		if resp.Diagnostics.HasError() {
			got = resp.Diagnostics[0].Detail()
		}
		if (wantErr == "") != (got == "") || !strings.Contains(got, wantErr) {
			t.Errorf("%q: got error %q, want %q", name, got, wantErr)
		}
	}
}

// TestAccRRsetResource_canonicalized verifies that the user's notation is kept
// when deSEC returns the same record in another one. Each step of a test case
// is followed by a plan that must be empty.
func TestAccRRsetResource_canonicalized(t *testing.T) {
	for rrtype, record := range map[string]string{
		"AAAA":  "2001:DB8:0::1",
		"CAA":   "0 issue letsencrypt.org",
		"HTTPS": `1 . alpn="h3,h2"`,
		"LOC":   "52 22 23.000 N 4 53 32.000 E 10.00m",
		"TLSA":  "3 1 1 " + strings.Repeat("AB", 32),
	} {
		t.Run(rrtype, func(t *testing.T) {
			providerConfig, factories := newTestAccEnv(t)
			domain := fmt.Sprintf("%s\nresource \"desec_domain\" \"test\" {\n  name = %q\n}\n", providerConfig, testAccDomainName(t, "canonical"))
			rdata := knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(record)})

			resource.Test(t, resource.TestCase{
				PreCheck:                 func() { testAccPreCheck(t) },
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{
					{
						Config: domain + fmt.Sprintf(`
resource "desec_rrset" "test" {
  domain  = desec_domain.test.name
  subname = "a"
  type    = %[1]q
  ttl     = 3600
  rdata   = [%[2]q]
}

resource "desec_records" "test" {
  domain = desec_domain.test.name
  rrsets = [{ subname = "b", type = %[1]q, ttl = 3600, rdata = [%[2]q] }]
}

resource "desec_records" "zonefile" {
  domain   = desec_domain.test.name
  zonefile = "c 3600 IN %[1]s ${%[2]q}\n"
}
`, rrtype, record),
						ConfigStateChecks: []statecheck.StateCheck{
							statecheck.ExpectKnownValue("desec_rrset.test", tfjsonpath.New("rdata"), rdata),
							statecheck.ExpectKnownValue("desec_records.test",
								tfjsonpath.New("rrsets").AtSliceIndex(0).AtMapKey("rdata"), rdata),
						},
					},
				},
			})
		})
	}
}

func TestAccTokenResource_canonicalized(t *testing.T) {
	providerConfig, factories := newTestAccEnv(t)
	config := func(maxAge, subnets string) string {
		return fmt.Sprintf(`%s
resource "desec_token" "test" {
  max_age         = %q
  allowed_subnets = %s
}
`, providerConfig, maxAge, subnets)
	}
	checks := func(maxAge string, subnets ...knownvalue.Check) []statecheck.StateCheck {
		return []statecheck.StateCheck{
			statecheck.ExpectKnownValue("desec_token.test", tfjsonpath.New("max_age"), knownvalue.StringExact(maxAge)),
			statecheck.ExpectKnownValue("desec_token.test", tfjsonpath.New("allowed_subnets"), knownvalue.ListExact(subnets)),
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config:      config("30d", `[]`),
				ExpectError: regexp.MustCompile("Invalid Duration"),
			},
			{
				Config:            config("24:00:00", `["192.0.2.1", "2001:db8::/32"]`),
				ConfigStateChecks: checks("24:00:00", knownvalue.StringExact("192.0.2.1"), knownvalue.StringExact("2001:db8::/32")),
			},
			{
				Config:            config("172800", `["192.0.2.2"]`),
				ConfigStateChecks: checks("172800", knownvalue.StringExact("192.0.2.2")),
			},
		},
	})
}

// TestAccTokenResource_noAllowedSubnets verifies that an empty list reaches
// deSEC, where it denies all access, instead of creating an unrestricted token.
func TestAccTokenResource_noAllowedSubnets(t *testing.T) {
	providerConfig, factories, client := newTestAccEnvWithClient(t)
	config := func(name, subnets string) string {
		return fmt.Sprintf("%s\nresource \"desec_token\" \"test\" {\n  name = %q\n  allowed_subnets = %s\n}\n", providerConfig, name, subnets)
	}
	step := func(name, subnets string, want int) resource.TestStep {
		return resource.TestStep{
			Config: config(name, subnets),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("desec_token.test", tfjsonpath.New("allowed_subnets"), knownvalue.ListSizeExact(want)),
			},
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccPreCheck(t) },
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			step("created-empty", "[]", 0),
			step("restricted", `["192.0.2.0/24"]`, 1),
			step("updated-empty", "[]", 0),
			{
				PreConfig: func() {
					tokens, err := client.ListTokens(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					for _, token := range tokens {
						if token.Name == "updated-empty" && len(token.AllowedSubnets) != 0 {
							t.Errorf("token is accessible from %v", token.AllowedSubnets)
						}
					}
				},
				Config:   config("updated-empty", "[]"),
				PlanOnly: true,
			},
		},
	})
}

// TestAccRecordsResource_exclusiveDeclaredCDS verifies that additional CDS
// records and the apex NS RRset can be declared with exclusive = true, and what
// happens to them once they no longer are.
func TestAccRecordsResource_exclusiveDeclaredCDS(t *testing.T) {
	domainName := testAccDomainName(t, "rec-cds")
	providerConfig, factories, client := newTestAccEnvWithClient(t)
	config := func(rrsets string) string {
		return fmt.Sprintf(`%s
resource "desec_domain" "test" {
  name = %q
}

resource "desec_records" "test" {
  domain    = desec_domain.test.name
  exclusive = true
  rrsets = [
    { subname = "www", type = "A", ttl = 3600, rdata = ["192.0.2.1"] },
    %s
  ]
}
`, providerConfig, domainName, rrsets)
	}
	cds := fmt.Sprintf(`{ subname = "", type = "CDS", ttl = 3600, rdata = ["12345 13 2 %s"] },`, strings.Repeat("ab", 32))
	ns := `{ subname = "", type = "NS", ttl = 3600, rdata = ["ns1.desec.io.", "ns2.desec.org.", "ns.example.net."] },`
	expectTypes := func(want string) func() {
		return func() {
			rrsets, err := client.ListRRsets(t.Context(), domainName, api.ListRRsetsOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, rs := range rrsets {
				got = append(got, rs.Type)
			}
			if s := strings.Join(got, " "); s != want {
				t.Errorf("got RRsets %q, want %q", s, want)
			}
		}
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			if useRealAPI() {
				t.Skip("the NS records of dedyn.io domains can't be changed")
			}
		},
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: config(cds + ns)},
			{PreConfig: expectTypes("CDS NS A"), Config: config("")},
			{PreConfig: expectTypes("NS A"), Config: config(cds + ns)},
			// Destroying the records keeps the NS RRset, which the domain needs.
			{Config: fmt.Sprintf("%s\nresource \"desec_domain\" \"test\" {\n  name = %q\n}\n", providerConfig, domainName)},
			{
				PreConfig: expectTypes("NS"),
				Config:    fmt.Sprintf("%s\nresource \"desec_domain\" \"test\" {\n  name = %q\n}\n", providerConfig, domainName),
				PlanOnly:  true,
			},
		},
	})
}
