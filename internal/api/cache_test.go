// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/timofurrer/terraform-provider-desec/internal/api"
	"github.com/timofurrer/terraform-provider-desec/internal/api/fake"
)

const listRequest = "GET /domains/example.com/rrsets/"

// newProxiedClient returns a client with the read cache enabled whose requests
// pass through intercept before they reach srv. If intercept returns true it has
// answered the request itself.
func newProxiedClient(t *testing.T, srv *fake.Server, intercept func(w http.ResponseWriter, r *http.Request) bool, opts ...api.ClientOption) *api.Client {
	t.Helper()
	target, err := url.Parse(strings.TrimSuffix(srv.URL(), "/api/v1"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !intercept(w, r) {
			proxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(front.Close)
	return api.NewClient(front.URL+"/api/v1", srv.Token(), append([]api.ClientOption{api.WithReadCache(true)}, opts...)...)
}

func isListRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/rrsets/")
}

func mustGet(t *testing.T, c *api.Client, subname, rrtype string) *api.RRset {
	t.Helper()
	rs, err := c.GetRRset(t.Context(), testDomain, subname, rrtype)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func TestReadCache_disabledByDefault(t *testing.T) {
	srv, c := newTestClient(t)
	seedRRsets(t, srv, 2)

	mustGet(t, c, "host-0", "A")
	mustGet(t, c, "host-0", "A")
	mustGet(t, c, "host-1", "A")
	assertRequests(t, srv, listRequest+"host-0/A/", listRequest+"host-0/A/", listRequest+"host-1/A/")
}

// The cache must not change what is read, only how.
func TestReadCache_sameResultAsWithoutCache(t *testing.T) {
	srv, cached := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 20)
	uncached := api.NewClient(srv.URL(), srv.Token())

	lookups := [][2]string{{"", "NS"}, {"@", "NS"}}
	for i := range 20 {
		lookups = append(lookups, [2]string{fmt.Sprintf("host-%d", i), "A"})
	}
	for _, l := range lookups {
		want, got := mustGet(t, uncached, l[0], l[1]), mustGet(t, cached, l[0], l[1])
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v: got %+v, want %+v", l, got, want)
		}
	}

	wantAll, err := uncached.ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	srv.ResetRequests()
	gotAll, err := cached.ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotAll, wantAll) {
		t.Errorf("got %+v, want %+v", gotAll, wantAll)
	}
	assertRequests(t, srv) // the listing is shared with GetRRset
}

// Terraform reads -parallelism many objects at once from a single provider
// process. However many there are, they have to share one listing.
func TestReadCache_concurrentReadsShareOneRequest(t *testing.T) {
	for _, serialize := range []bool{true, false} {
		t.Run(fmt.Sprintf("serialize_requests=%t", serialize), func(t *testing.T) {
			srv, c := newTestClient(t, api.WithReadCache(true), api.WithSerializeRequests(serialize))
			seedRRsets(t, srv, 100)

			var wg sync.WaitGroup
			for i := range 100 {
				wg.Go(func() {
					subname := fmt.Sprintf("host-%d", i)
					rs, err := c.GetRRset(t.Context(), testDomain, subname, "A")
					if err != nil {
						t.Error(err)
					} else if rs.Subname != subname {
						t.Errorf("got %q, want %q", rs.Subname, subname)
					}
				})
			}
			wg.Wait()
			assertRequests(t, srv, listRequest)
		})
	}
}

func TestReadCache_moreThanOnePage(t *testing.T) {
	srv, c := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 600)

	for i := range 600 {
		mustGet(t, c, fmt.Sprintf("host-%d", i), "A")
	}
	assertRequests(t, srv, listRequest, listRequest+"?cursor=", listRequest+"?cursor=500")
}

func TestReadCache_writesInvalidate(t *testing.T) {
	const subname = "host-0"
	put := func(records ...string) func(context.Context, *api.Client) error {
		return func(ctx context.Context, c *api.Client) error {
			_, err := c.BulkPutRRsets(ctx, testDomain, []api.BulkPutRRsetEntry{{Subname: subname, Type: "A", TTL: 3600, Records: records}})
			return err
		}
	}

	tests := []struct {
		name  string
		write func(context.Context, *api.Client) error
		want  string // the record of host-0 afterwards, "" if it's gone
	}{
		{"UpdateRRset", func(ctx context.Context, c *api.Client) error {
			_, err := c.UpdateRRset(ctx, testDomain, subname, "A", api.UpdateRRsetOptions{TTL: 3600, Records: []string{"192.0.2.2"}})
			return err
		}, "192.0.2.2"},
		{"DeleteRRset", func(ctx context.Context, c *api.Client) error {
			return c.DeleteRRset(ctx, testDomain, subname, "A")
		}, ""},
		{"BulkPutRRsets changes", put("192.0.2.2"), "192.0.2.2"},
		{"BulkPutRRsets deletes", put(), ""},
		{"DeleteDomain", func(ctx context.Context, c *api.Client) error {
			return c.DeleteDomain(ctx, testDomain)
		}, ""},
		{"DeleteRRset and CreateRRset", func(ctx context.Context, c *api.Client) error {
			if err := c.DeleteRRset(ctx, testDomain, subname, "A"); err != nil {
				return err
			}
			if _, err := c.GetRRset(ctx, testDomain, subname, "A"); !api.IsNotFound(err) {
				return fmt.Errorf("expected not found, got %w", err)
			}
			_, err := c.CreateRRset(ctx, testDomain, api.CreateRRsetOptions{Subname: subname, Type: "A", TTL: 3600, Records: []string{"192.0.2.3"}})
			return err
		}, "192.0.2.3"},
		{"DeleteDomain and CreateDomain", func(ctx context.Context, c *api.Client) error {
			if err := c.DeleteDomain(ctx, testDomain); err != nil {
				return err
			}
			if _, err := c.GetRRset(ctx, testDomain, subname, "A"); !api.IsNotFound(err) {
				return fmt.Errorf("expected not found, got %w", err)
			}
			_, err := c.CreateDomain(ctx, api.CreateDomainOptions{Name: testDomain})
			if err != nil {
				return err
			}
			_, err = c.CreateRRset(ctx, testDomain, api.CreateRRsetOptions{Subname: subname, Type: "A", TTL: 3600, Records: []string{"192.0.2.4"}})
			return err
		}, "192.0.2.4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := newTestClient(t, api.WithReadCache(true))
			seedRRsets(t, srv, 2)
			mustGet(t, c, subname, "A")

			if err := tt.write(t.Context(), c); err != nil {
				t.Fatal(err)
			}

			rs, err := c.GetRRset(t.Context(), testDomain, subname, "A")
			if tt.want == "" {
				if !api.IsNotFound(err) {
					t.Fatalf("expected not found, got %+v, %v", rs, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(rs.Records) != 1 || rs.Records[0] != tt.want {
				t.Errorf("got records %q, want %q", rs.Records, tt.want)
			}
		})
	}
}

// A write that reported an error may still have been executed, for example when
// only its response was lost.
func TestReadCache_failedWriteInvalidates(t *testing.T) {
	srv, _ := newTestClient(t)
	seedRRsets(t, srv, 1)
	backend := api.NewClient(srv.URL(), srv.Token())
	c := newProxiedClient(t, srv, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPatch {
			return false
		}
		if _, err := backend.UpdateRRset(r.Context(), testDomain, "host-0", "A", api.UpdateRRsetOptions{TTL: 3600, Records: []string{"192.0.2.2"}}); err != nil {
			t.Error(err)
		}
		http.Error(w, "lost", http.StatusBadGateway)
		return true
	})

	mustGet(t, c, "host-0", "A")
	if _, err := c.UpdateRRset(t.Context(), testDomain, "host-0", "A", api.UpdateRRsetOptions{TTL: 3600, Records: []string{"192.0.2.2"}}); err == nil {
		t.Fatal("expected an error")
	}
	if got := mustGet(t, c, "host-0", "A").Records[0]; got != "192.0.2.2" {
		t.Errorf("got stale record %q", got)
	}
}

func TestReadCache_writeKeepsOtherDomains(t *testing.T) {
	srv, c := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 1)
	if _, err := c.CreateDomain(t.Context(), api.CreateDomainOptions{Name: "example.org"}); err != nil {
		t.Fatal(err)
	}
	mustGet(t, c, "host-0", "A")
	srv.ResetRequests()

	if _, err := c.CreateRRset(t.Context(), "example.org", api.CreateRRsetOptions{Subname: "www", Type: "A", TTL: 3600, Records: []string{"192.0.2.1"}}); err != nil {
		t.Fatal(err)
	}
	mustGet(t, c, "host-0", "A")
	assertRequests(t, srv, "POST /domains/example.org/rrsets/")
}

// A listing that is still being retrieved while a write completes may contain the
// state from before that write. Reads that start after the write must not get it.
func TestReadCache_writeDuringListing(t *testing.T) {
	srv, _ := newTestClient(t)
	seedRRsets(t, srv, 1)

	listed, release := make(chan struct{}), make(chan struct{})
	var intercepted atomic.Bool
	backend := api.NewClient(srv.URL(), srv.Token())
	c := newProxiedClient(t, srv, func(w http.ResponseWriter, r *http.Request) bool {
		if !isListRequest(r) || intercepted.Swap(true) {
			return false
		}
		rs, err := backend.GetRRset(r.Context(), testDomain, "host-0", "A")
		if err != nil {
			t.Error(err)
			return false
		}
		close(listed)
		<-release // the response is on its way for a while
		_, _ = fmt.Fprintf(w, `[{"subname":"host-0","type":"A","ttl":3600,"records":[%q]}]`, rs.Records[0])
		return true
	}, api.WithSerializeRequests(false)) // otherwise the write waits for the listing

	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := c.GetRRset(t.Context(), testDomain, "host-0", "A"); err != nil {
			t.Error(err)
		}
	})
	<-listed
	if _, err := c.UpdateRRset(t.Context(), testDomain, "host-0", "A", api.UpdateRRsetOptions{TTL: 3600, Records: []string{"192.0.2.2"}}); err != nil {
		t.Fatal(err)
	}
	// This read doesn't wait for the outdated listing either.
	if got := mustGet(t, c, "host-0", "A").Records[0]; got != "192.0.2.2" {
		t.Errorf("read during the outdated listing: got stale record %q", got)
	}
	close(release)
	wg.Wait()
	if got := mustGet(t, c, "host-0", "A").Records[0]; got != "192.0.2.2" {
		t.Errorf("read after the outdated listing: got stale record %q", got)
	}
}

// Wrongly reporting an RRset as missing would make Terraform create it again, so
// the cache leaves that decision to the API.
func TestReadCache_missAsksAPI(t *testing.T) {
	srv, c := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 1)
	mustGet(t, c, "host-0", "A")
	srv.ResetRequests()

	if _, err := c.GetRRset(t.Context(), testDomain, "new", "A"); !api.IsNotFound(err) {
		t.Fatalf("expected not found, got %v", err)
	}
	assertRequests(t, srv, listRequest+"new/A/")

	// Created by somebody else after the listing was retrieved.
	if _, err := api.NewClient(srv.URL(), srv.Token()).CreateRRset(t.Context(), testDomain, api.CreateRRsetOptions{Subname: "new", Type: "A", TTL: 3600, Records: []string{"192.0.2.1"}}); err != nil {
		t.Fatal(err)
	}
	mustGet(t, c, "new", "A")
}

// If the collection can't be listed, reads must work as without the cache and not
// try to list it again for every object.
func TestReadCache_listingRefused(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv, _ := newTestClient(t)
			seedRRsets(t, srv, 3)
			var lists atomic.Int32
			c := newProxiedClient(t, srv, func(w http.ResponseWriter, r *http.Request) bool {
				if !isListRequest(r) {
					return false
				}
				lists.Add(1)
				http.Error(w, "refused", status)
				return true
			})

			for i := range 3 {
				mustGet(t, c, fmt.Sprintf("host-%d", i), "A")
			}
			var apiErr *api.APIError
			if _, err := c.ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{}); !errors.As(err, &apiErr) || apiErr.StatusCode != status {
				t.Errorf("expected HTTP %d, got %v", status, err)
			}
			if got := lists.Load(); got != 1 {
				t.Errorf("tried to list %d times, want 1", got)
			}
		})
	}
}

func TestReadCache_missingDomain(t *testing.T) {
	_, c := newTestClient(t, api.WithReadCache(true))
	if _, err := c.GetRRset(t.Context(), "missing.example", "www", "A"); !api.IsNotFound(err) {
		t.Errorf("GetRRset: expected not found, got %v", err)
	}
	if _, err := c.ListRRsets(t.Context(), "missing.example", api.ListRRsetsOptions{}); !api.IsNotFound(err) {
		t.Errorf("ListRRsets: expected not found, got %v", err)
	}
}

// Running into the rate limit must be reported, not worked around with even more
// requests, and must not stick.
func TestReadCache_rateLimited(t *testing.T) {
	srv, _ := newTestClient(t)
	seedRRsets(t, srv, 1)
	var limited atomic.Bool
	var requests atomic.Int32
	limited.Store(true)
	c := newProxiedClient(t, srv, func(w http.ResponseWriter, _ *http.Request) bool {
		requests.Add(1)
		if limited.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return true
		}
		return false
	}, api.WithMaxRetries(1))

	if _, err := c.GetRRset(t.Context(), testDomain, "host-0", "A"); err == nil || api.IsNotFound(err) {
		t.Fatalf("expected a rate limit error, got %v", err)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("got %d requests, want 1", got)
	}
	limited.Store(false)
	mustGet(t, c, "host-0", "A")
}

func TestReadCache_cancelledContext(t *testing.T) {
	srv, _ := newTestClient(t)
	seedRRsets(t, srv, 1)
	listing, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	c := newProxiedClient(t, srv, func(_ http.ResponseWriter, r *http.Request) bool {
		if isListRequest(r) {
			once.Do(func() {
				close(listing)
				<-release
			})
		}
		return false
	})

	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := c.GetRRset(t.Context(), testDomain, "host-0", "A"); err != nil {
			t.Errorf("the reader that retrieves the listing: %v", err)
		}
	})
	<-listing

	// A reader that waits for the listing gives up when its context ends, without
	// affecting the reader that retrieves it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := c.GetRRset(ctx, testDomain, "host-0", "A"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected the deadline to be exceeded, got %v", err)
	}
	close(release)
	wg.Wait()

	// A listing that failed because its context was cancelled is retrieved again.
	fresh := api.NewClient(srv.URL(), srv.Token(), api.WithReadCache(true))
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fresh.GetRRset(cancelled, testDomain, "host-0", "A"); !errors.Is(err, context.Canceled) {
		t.Errorf("expected the context to be cancelled, got %v", err)
	}
	mustGet(t, fresh, "host-0", "A")
}

// Each client has a cache of its own.
func TestReadCache_isolatedPerClient(t *testing.T) {
	srv, a := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 1)
	b := api.NewClient(srv.URL(), srv.Token(), api.WithReadCache(true))

	mustGet(t, a, "host-0", "A")
	mustGet(t, b, "host-0", "A")
	assertRequests(t, srv, listRequest, listRequest)

	// Documented limitation: b doesn't know about writes of a.
	if _, err := a.UpdateRRset(t.Context(), testDomain, "host-0", "A", api.UpdateRRsetOptions{TTL: 3600, Records: []string{"192.0.2.2"}}); err != nil {
		t.Fatal(err)
	}
	if got := mustGet(t, a, "host-0", "A").Records[0]; got != "192.0.2.2" {
		t.Errorf("a: got stale record %q", got)
	}
	if got := mustGet(t, b, "host-0", "A").Records[0]; got != "192.0.2.1" {
		t.Errorf("b: got %q, expected its own listing to be untouched", got)
	}
}

func TestReadCache_returnsCopies(t *testing.T) {
	srv, c := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 1)

	rs := mustGet(t, c, "host-0", "A")
	rs.TTL, rs.Records[0] = 1, "changed"
	all, err := c.ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range all {
		all[i].Records[0] = "changed"
	}

	if rs := mustGet(t, c, "host-0", "A"); rs.TTL != 3600 || rs.Records[0] != "192.0.2.1" {
		t.Errorf("the cached RRset was changed: %+v", rs)
	}
}

func TestReadCache_bypassed(t *testing.T) {
	srv, c := newTestClient(t, api.WithReadCache(true))
	seedRRsets(t, srv, 1)
	mustGet(t, c, "host-0", "A")
	srv.ResetRequests()

	subname := "host-0"
	for _, opts := range []api.ListRRsetsOptions{{SkipCache: true}, {Subname: &subname}} {
		if _, err := c.ListRRsets(t.Context(), testDomain, opts); err != nil {
			t.Fatal(err)
		}
	}
	assertRequests(t, srv, listRequest, listRequest+"?subname=host-0")
}

// seedToken creates a token with a policy using a client of its own, which it
// returns together with them.
func seedToken(t *testing.T, srv *fake.Server) (*api.Client, *api.Token, *api.TokenPolicy) {
	t.Helper()
	c := api.NewClient(srv.URL(), srv.Token())
	tok, err := c.CreateToken(t.Context(), api.CreateTokenOptions{AllowedSubnets: []string{"192.0.2.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := c.CreateTokenPolicy(t.Context(), tok.ID, api.CreateTokenPolicyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	srv.ResetRequests()
	return c, tok, policy
}

func policiesRequest(tokenID string) string {
	return "GET /auth/tokens/" + tokenID + "/policies/rrsets/"
}

func TestReadCache_tokens(t *testing.T) {
	srv, cached := newTestClient(t, api.WithReadCache(true))
	uncached, tok, policy := seedToken(t, srv)
	_, other, _ := seedToken(t, srv)

	for _, id := range []string{tok.ID, tok.ID, other.ID} {
		want, err := uncached.GetToken(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := cached.GetToken(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v, want %+v", got, want)
		}
		got.AllowedSubnets[0] = "changed" // must not end up in the cache
	}
	wantPolicy, err := uncached.GetTokenPolicy(t.Context(), tok.ID, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.ResetRequests()
	for range 2 {
		got, err := cached.GetTokenPolicy(t.Context(), tok.ID, policy.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, wantPolicy) {
			t.Errorf("got %+v, want %+v", got, wantPolicy)
		}
	}
	if _, err := cached.GetToken(t.Context(), other.ID); err != nil {
		t.Fatal(err)
	}
	assertRequests(t, srv, policiesRequest(tok.ID))
}

func TestReadCache_tokenWritesInvalidate(t *testing.T) {
	tests := []struct {
		name             string
		write            func(ctx context.Context, c *api.Client, tokenID, policyID string) error
		tokens, policies bool // whether they are listed again afterwards
	}{
		{"CreateToken", func(ctx context.Context, c *api.Client, _, _ string) error {
			_, err := c.CreateToken(ctx, api.CreateTokenOptions{})
			return err
		}, true, false},
		{"UpdateToken", func(ctx context.Context, c *api.Client, tokenID, _ string) error {
			_, err := c.UpdateToken(ctx, tokenID, api.UpdateTokenOptions{})
			return err
		}, true, true},
		{"DeleteToken", func(ctx context.Context, c *api.Client, tokenID, _ string) error {
			return c.DeleteToken(ctx, tokenID)
		}, true, true},
		{"CreateTokenPolicy", func(ctx context.Context, c *api.Client, tokenID, _ string) error {
			domain := testDomain
			_, err := c.CreateTokenPolicy(ctx, tokenID, api.CreateTokenPolicyOptions{Domain: &domain})
			return err
		}, false, true},
		{"UpdateTokenPolicy", func(ctx context.Context, c *api.Client, tokenID, policyID string) error {
			_, err := c.UpdateTokenPolicy(ctx, tokenID, policyID, api.UpdateTokenPolicyOptions{PermWrite: true})
			return err
		}, false, true},
		{"DeleteTokenPolicy", func(ctx context.Context, c *api.Client, tokenID, policyID string) error {
			return c.DeleteTokenPolicy(ctx, tokenID, policyID)
		}, false, true},
		{"CreateDomain", func(ctx context.Context, c *api.Client, _, _ string) error {
			_, err := c.CreateDomain(ctx, api.CreateDomainOptions{Name: "example.org"})
			return err
		}, true, true},
		{"DeleteDomain", func(ctx context.Context, c *api.Client, _, _ string) error {
			return c.DeleteDomain(ctx, testDomain)
		}, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := newTestClient(t)
			_, tok, policy := seedToken(t, srv)

			// Read while the write is on its way, so that the cache holds the state
			// from before the write. Dropping it only before the write isn't enough.
			var c *api.Client
			read := func() {
				if _, err := c.GetToken(t.Context(), tok.ID); err != nil && !api.IsNotFound(err) {
					t.Error(err)
				}
				if _, err := c.GetTokenPolicy(t.Context(), tok.ID, policy.ID); err != nil && !api.IsNotFound(err) {
					t.Error(err)
				}
			}
			c = newProxiedClient(t, srv, func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodGet {
					read()
				}
				return false
			})

			if err := tt.write(t.Context(), c, tok.ID, policy.ID); err != nil {
				t.Fatal(err)
			}
			srv.ResetRequests()
			read()
			if got := slices.Contains(srv.Requests(), "GET /auth/tokens/"); got != tt.tokens {
				t.Errorf("tokens listed again: got %t, want %t", got, tt.tokens)
			}
			if got := slices.Contains(srv.Requests(), policiesRequest(tok.ID)); got != tt.policies {
				t.Errorf("policies listed again: got %t, want %t", got, tt.policies)
			}
		})
	}
}
