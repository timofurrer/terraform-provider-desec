// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/go-querystring/query"
)

// RRset represents a DNS Resource Record Set within a domain.
type RRset struct {
	Created string   `json:"created"`
	Domain  string   `json:"domain"`
	Subname string   `json:"subname"`
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Records []string `json:"records"`
	TTL     int      `json:"ttl"`
	Touched string   `json:"touched"`
}

// rrsetSubnameForURL returns the subname to use in a URL path segment.
// The deSEC API uses "@" for the zone apex in individual endpoints.
// An empty subname or "@" is normalized to "@".
func rrsetSubnameForURL(subname string) string {
	if subname == "" || subname == "@" {
		return "@"
	}
	return subname
}

// rrsetSubnameForBody returns the subname to use in a JSON request body.
// The deSEC API expects an empty string for the zone apex in request bodies.
func rrsetSubnameForBody(subname string) string {
	if subname == "@" {
		return ""
	}
	return subname
}

// rrsetPath returns the URL path for a specific RRset.
func rrsetPath(domain, subname, rrtype string) string {
	return fmt.Sprintf("/domains/%s/rrsets/%s/%s/", domain, rrsetSubnameForURL(subname), rrtype)
}

// CreateRRsetOptions are the body parameters for CreateRRset.
type CreateRRsetOptions struct {
	Subname string   `json:"subname"`
	Type    string   `json:"type"`
	TTL     int      `json:"ttl"`
	Records []string `json:"records"`
}

// CreateRRset creates a new RRset within a domain.
func (c *Client) CreateRRset(ctx context.Context, domain string, opts CreateRRsetOptions) (*RRset, error) {
	defer c.cache.invalidateRRsets(domain)

	// Normalise subname for the JSON body (apex must be an empty string).
	opts.Subname = rrsetSubnameForBody(opts.Subname)
	resp, err := c.doLocked(ctx, http.MethodPost, fmt.Sprintf("/domains/%s/rrsets/", domain), domain, opts)
	if err != nil {
		return nil, fmt.Errorf("creating rrset %s/%s/%s: %w", domain, opts.Subname, opts.Type, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusCreated); err != nil {
		return nil, fmt.Errorf("creating rrset %s/%s/%s: %w", domain, opts.Subname, opts.Type, err)
	}

	var rrset RRset
	if err := json.NewDecoder(resp.Body).Decode(&rrset); err != nil {
		return nil, fmt.Errorf("decoding create rrset response: %w", err)
	}
	return &rrset, nil
}

// GetRRset retrieves a specific RRset by domain, subname, and type.
// With the read cache enabled, it's looked up in the listing of the domain first.
func (c *Client) GetRRset(ctx context.Context, domain, subname, rrtype string) (*RRset, error) {
	if c.cache != nil {
		rrset, found, err := c.cache.rrsets.get(ctx, domain, newRRsetKey(subname, rrtype))
		if err != nil {
			return nil, fmt.Errorf("getting rrset %s/%s/%s: %w", domain, subname, rrtype, err)
		}
		if found {
			return &rrset, nil
		}
	}

	resp, err := c.doLocked(ctx, http.MethodGet, rrsetPath(domain, subname, rrtype), domain, nil)
	if err != nil {
		return nil, fmt.Errorf("getting rrset %s/%s/%s: %w", domain, subname, rrtype, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, fmt.Errorf("getting rrset %s/%s/%s: %w", domain, subname, rrtype, err)
	}

	var rrset RRset
	if err := json.NewDecoder(resp.Body).Decode(&rrset); err != nil {
		return nil, fmt.Errorf("decoding get rrset response: %w", err)
	}
	return &rrset, nil
}

// ListRRsetsOptions are the optional filter parameters for ListRRsets.
type ListRRsetsOptions struct {
	// Subname, when non-nil, filters results to RRsets with this subname.
	Subname *string `url:"subname,omitempty"`
	// Type, when non-nil, filters results to RRsets of this DNS type.
	Type *string `url:"type,omitempty"`
	// SkipCache always asks the API. It must be set when the result decides what
	// is written, because RRsets may have been changed by somebody else.
	SkipCache bool `url:"-"`
}

// ListRRsets retrieves all RRsets in a domain, with optional subname and type filters.
// With the read cache enabled, a listing without filters is shared with GetRRset.
func (c *Client) ListRRsets(ctx context.Context, domain string, opts ListRRsetsOptions) ([]RRset, error) {
	if c.cache != nil && opts == (ListRRsetsOptions{}) {
		return c.cache.rrsets.all(ctx, domain)
	}
	return c.listRRsets(ctx, domain, opts)
}

// listRRsets is ListRRsets without the read cache.
func (c *Client) listRRsets(ctx context.Context, domain string, opts ListRRsetsOptions) ([]RRset, error) {
	params, err := query.Values(opts)
	if err != nil {
		return nil, fmt.Errorf("encoding list rrsets query params: %w", err)
	}

	rrsets, err := listAll[RRset](fmt.Sprintf("/domains/%s/rrsets/", domain), params, func(path string) (*http.Response, error) {
		return c.doLocked(ctx, http.MethodGet, path, domain, nil)
	})
	if err != nil {
		return nil, fmt.Errorf("listing rrsets for domain %q: %w", domain, err)
	}
	return rrsets, nil
}

// UpdateRRsetOptions are the body parameters for UpdateRRset.
type UpdateRRsetOptions struct {
	TTL     int      `json:"ttl"`
	Records []string `json:"records"`
}

// UpdateRRset updates the TTL and records of an existing RRset.
func (c *Client) UpdateRRset(ctx context.Context, domain, subname, rrtype string, opts UpdateRRsetOptions) (*RRset, error) {
	defer c.cache.invalidateRRsets(domain)

	resp, err := c.doLocked(ctx, http.MethodPatch, rrsetPath(domain, subname, rrtype), domain, opts)
	if err != nil {
		return nil, fmt.Errorf("updating rrset %s/%s/%s: %w", domain, subname, rrtype, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, fmt.Errorf("updating rrset %s/%s/%s: %w", domain, subname, rrtype, err)
	}

	var rrset RRset
	if err := json.NewDecoder(resp.Body).Decode(&rrset); err != nil {
		return nil, fmt.Errorf("decoding update rrset response: %w", err)
	}
	return &rrset, nil
}

// BulkPutRRsetEntry is a single entry in a bulk PUT request.
// All fields are required. An empty Records slice signals deletion of that RRset.
type BulkPutRRsetEntry struct {
	Subname string   `json:"subname"`
	Type    string   `json:"type"`
	TTL     int      `json:"ttl"`
	Records []string `json:"records"`
}

// BulkPutRRsets performs an atomic bulk PUT on a domain's RRsets.
// All fields (subname, type, ttl, records) are required for each entry.
// Entries with an empty Records slice are deleted; others are created or updated.
// Returns the RRsets that were created or updated (deletions are not included).
func (c *Client) BulkPutRRsets(ctx context.Context, domain string, rrsets []BulkPutRRsetEntry) ([]RRset, error) {
	defer c.cache.invalidateRRsets(domain)

	entries := make([]BulkPutRRsetEntry, len(rrsets))
	for i, rs := range rrsets {
		e := BulkPutRRsetEntry{
			Subname: rrsetSubnameForBody(rs.Subname),
			Type:    rs.Type,
			TTL:     rs.TTL,
			Records: rs.Records,
		}
		if e.Records == nil {
			e.Records = []string{}
		}
		entries[i] = e
	}

	resp, err := c.doLocked(ctx, http.MethodPut, fmt.Sprintf("/domains/%s/rrsets/", domain), domain, entries)
	if err != nil {
		return nil, fmt.Errorf("bulk putting rrsets for domain %q: %w", domain, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, fmt.Errorf("bulk putting rrsets for domain %q: %w", domain, err)
	}

	var result []RRset
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decoding bulk put rrsets response: %w", err)
	}
	return result, nil
}

// DeleteRRset deletes an RRset by domain, subname, and type.
func (c *Client) DeleteRRset(ctx context.Context, domain, subname, rrtype string) error {
	defer c.cache.invalidateRRsets(domain)

	resp, err := c.doLocked(ctx, http.MethodDelete, rrsetPath(domain, subname, rrtype), domain, nil)
	if err != nil {
		return fmt.Errorf("deleting rrset %s/%s/%s: %w", domain, subname, rrtype, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusNoContent); err != nil {
		return fmt.Errorf("deleting rrset %s/%s/%s: %w", domain, subname, rrtype, err)
	}
	return nil
}
