// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

// TestClient_maxRetries verifies that the initial request doesn't count as a retry.
func TestClient_maxRetries(t *testing.T) {
	for _, maxRetries := range []int{0, 1} {
		var requests atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()

		c := api.NewClient(srv.URL, "token", api.WithMaxRetries(maxRetries))
		if _, err := c.GetDomain(t.Context(), "example.com"); err == nil {
			t.Error("expected an error")
		}
		if got, want := int(requests.Load()), maxRetries+1; got != want {
			t.Errorf("max retries %d: got %d requests, want %d", maxRetries, got, want)
		}
	}
}
