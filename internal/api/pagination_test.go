// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/timofurrer/terraform-provider-desec/internal/api"
	"github.com/timofurrer/terraform-provider-desec/internal/api/fake"
)

const testDomain = "example.com"

// newTestClient starts a fake server with testDomain, which has an NS RRset at
// the apex, and returns it together with a client. The request log is empty.
func newTestClient(t *testing.T, opts ...api.ClientOption) (*fake.Server, *api.Client) {
	t.Helper()
	srv := fake.NewServer()
	t.Cleanup(srv.Close)
	c := api.NewClient(srv.URL(), srv.Token(), opts...)
	if _, err := c.CreateDomain(t.Context(), api.CreateDomainOptions{Name: testDomain}); err != nil {
		t.Fatal(err)
	}
	srv.ResetRequests()
	return srv, c
}

// seedRRsets creates n A RRsets named host-0, host-1, ... in testDomain using a
// client of its own, so that nothing ends up in the cache of the tested client.
func seedRRsets(t *testing.T, srv *fake.Server, n int) {
	t.Helper()
	entries := make([]api.BulkPutRRsetEntry, n)
	for i := range entries {
		entries[i] = api.BulkPutRRsetEntry{Subname: fmt.Sprintf("host-%d", i), Type: "A", TTL: 3600, Records: []string{"192.0.2.1"}}
	}
	if _, err := api.NewClient(srv.URL(), srv.Token()).BulkPutRRsets(t.Context(), testDomain, entries); err != nil {
		t.Fatal(err)
	}
	srv.ResetRequests()
}

func assertRequests(t *testing.T, srv *fake.Server, want ...string) {
	t.Helper()
	if got := srv.Requests(); !slices.Equal(got, want) {
		t.Errorf("unexpected requests\n got: %q\nwant: %q", got, want)
	}
}

func TestListRRsets_pagination(t *testing.T) {
	const path = "GET /domains/example.com/rrsets/"

	tests := []struct {
		name     string
		rrsets   int // including the NS RRset at the apex
		requests []string
	}{
		{"a full page needs one request", 500, []string{path}},
		{"more than a page", 501, []string{path, path + "?cursor=", path + "?cursor=500"}},
		{"three pages", 1001, []string{path, path + "?cursor=", path + "?cursor=500", path + "?cursor=1000"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, c := newTestClient(t)
			seedRRsets(t, srv, tt.rrsets-1)

			rrsets, err := c.ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{})
			if err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, rs := range rrsets {
				seen[rs.Subname+"/"+rs.Type] = true
			}
			if len(rrsets) != tt.rrsets || len(seen) != tt.rrsets {
				t.Errorf("got %d RRsets, %d distinct, want %d", len(rrsets), len(seen), tt.rrsets)
			}
			assertRequests(t, srv, tt.requests...)
		})
	}
}

func TestListRRsets_paginationKeepsFilters(t *testing.T) {
	srv, c := newTestClient(t)
	seedRRsets(t, srv, 501)

	rrtype := "A"
	rrsets, err := c.ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{Type: &rrtype})
	if err != nil {
		t.Fatal(err)
	}
	if len(rrsets) != 501 {
		t.Errorf("got %d RRsets, want 501", len(rrsets))
	}
	const path = "GET /domains/example.com/rrsets/"
	assertRequests(t, srv, path+"?type=A", path+"?cursor=&type=A", path+"?cursor=500&type=A")
}

// A 400 for any other reason must be reported instead of being retried.
func TestListRRsets_otherBadRequest(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		http.Error(w, `{"detail":"nope"}`, http.StatusBadRequest)
	}))
	t.Cleanup(srv.Close)

	if _, err := api.NewClient(srv.URL, "token").ListRRsets(t.Context(), testDomain, api.ListRRsetsOptions{}); err == nil {
		t.Error("expected an error")
	}
	if requests != 1 {
		t.Errorf("got %d requests, want 1", requests)
	}
}
