// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// linkNextRe matches the `next` relation in a Link header.
// Example: <https://desec.io/api/v1/domains/?cursor=abc>; rel="next".
var linkNextRe = regexp.MustCompile(`<[^>]+[?&]cursor=([^>&]+)[^>]*>;\s*rel="next"`)

// parseCursorNext extracts the cursor value for the next page from a Link header.
// Returns an empty string if there is no next page.
func parseCursorNext(linkHeader string) string {
	if linkHeader == "" {
		return ""
	}
	m := linkNextRe.FindStringSubmatch(linkHeader)
	if len(m) < 2 {
		return ""
	}
	decoded, err := url.QueryUnescape(m[1])
	if err != nil {
		return m[1]
	}
	return decoded
}

// listAll retrieves every item of a collection, following pagination. The get
// function performs a single GET request for the given path.
//
// deSEC answers with at most 500 items. A larger collection is only served in
// pagination mode: without a cursor parameter the response is HTTP 400 with a
// Link header pointing to the first page, which has an empty cursor. Smaller
// collections are therefore listed with exactly one request.
func listAll[T any](path string, params url.Values, get func(path string) (*http.Response, error)) ([]T, error) {
	var all []T
	query := maps.Clone(params)

	for {
		pagePath := path
		if len(query) > 0 {
			pagePath += "?" + query.Encode()
		}

		page, link, err := getPage[T](pagePath, get)
		if err != nil {
			if !query.Has("cursor") && isPaginationRequired(err, link) {
				query = withCursor(query, "")
				continue
			}
			return nil, err
		}
		if all == nil {
			all = page // most collections fit on one page, so don't copy it
		} else {
			all = append(all, page...)
		}

		next := parseCursorNext(link)
		if next == "" {
			return all, nil
		}
		query = withCursor(query, next)
	}
}

// withCursor sets the cursor in query, which may be nil.
func withCursor(query url.Values, cursor string) url.Values {
	if query == nil {
		query = url.Values{}
	}
	query.Set("cursor", cursor)
	return query
}

// getPage retrieves a single page and the Link header sent along with it.
// The Link header is also returned when the API responded with an error.
func getPage[T any](path string, get func(path string) (*http.Response, error)) ([]T, string, error) {
	resp, err := get(path)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close() //nolint:errcheck

	link := resp.Header.Get("Link")
	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, link, err
	}

	var page []T
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		return nil, link, fmt.Errorf("decoding response: %w", err)
	}
	return page, link, nil
}

// isPaginationRequired reports whether deSEC refused to list a collection only
// because it is too large to be returned without pagination.
func isPaginationRequired(err error, link string) bool {
	return hasStatus(err, http.StatusBadRequest) && strings.Contains(link, `rel="first"`)
}
