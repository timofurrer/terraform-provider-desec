// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// readCache answers reads of single objects from listings of whole collections,
// so that reading many objects of a collection takes one request instead of one
// request per object.
//
// # Isolation
//
// All cache state lives in this struct, which belongs to exactly one Client.
// There is deliberately no package-level state. The provider creates one Client
// each time it is configured, so nothing is shared between provider
// configurations (aliases), API tokens, or Terraform runs, and nothing is ever
// written to disk. Terraform starts one provider process per provider
// configuration and sends all concurrent operations to it, which is why the
// cache works with any -parallelism.
//
// # Consistency
//
//   - Every write drops the listings it may affect once it completed, whether it
//     succeeded or not. A read that starts after a write never sees older data.
//   - The cache never reports an object as missing. If a listing doesn't contain
//     an object, or can't be retrieved, the caller asks the API for that object.
//   - Changes made by anybody else after a listing was retrieved are not seen.
//
// # Adding a collection
//
// Add a listingCache field, set it up in newReadCache, reset it in clear, look
// objects up in the client's Get method, and call invalidate in every method that
// writes to the collection.
//
// A nil *readCache is a valid cache that is disabled.
type readCache struct {
	// rrsets holds the RRsets per domain name.
	rrsets listingCache[rrsetKey, RRset]
	// tokens holds the tokens of the account in scope "".
	tokens listingCache[string, Token]
	// policies holds the token policies per token ID.
	policies listingCache[string, TokenPolicy]
}

func newReadCache(c *Client) *readCache {
	return &readCache{
		rrsets: listingCache[rrsetKey, RRset]{
			list: func(ctx context.Context, domain string) ([]RRset, error) {
				return c.listRRsets(ctx, domain, ListRRsetsOptions{})
			},
			key: func(rs *RRset) rrsetKey { return newRRsetKey(rs.Subname, rs.Type) },
			clone: func(rs RRset) RRset {
				rs.Records = slices.Clone(rs.Records)
				return rs
			},
		},
		tokens: listingCache[string, Token]{
			list: func(ctx context.Context, _ string) ([]Token, error) {
				return c.ListTokens(ctx)
			},
			key: func(t *Token) string { return t.ID },
			clone: func(t Token) Token {
				t.AllowedSubnets = slices.Clone(t.AllowedSubnets)
				return t
			},
		},
		policies: listingCache[string, TokenPolicy]{
			list:  c.ListTokenPolicies,
			key:   func(p *TokenPolicy) string { return p.ID },
			clone: func(p TokenPolicy) TokenPolicy { return p },
		},
	}
}

// clear drops everything. It is used for writes to domains, because these have
// side effects on other collections: deleting a domain deletes its RRsets, and
// creating one may add a policy to the token that was used.
func (c *readCache) clear() {
	if c == nil {
		return
	}
	c.rrsets.clear()
	c.tokens.clear()
	c.policies.clear()
}

// invalidateRRsets drops the RRsets of a domain.
func (c *readCache) invalidateRRsets(domain string) {
	if c == nil {
		return
	}
	c.rrsets.invalidate(domain)
}

// invalidateTokens drops the tokens.
func (c *readCache) invalidateTokens() {
	if c == nil {
		return
	}
	c.tokens.invalidate("")
}

// invalidatePolicies drops the policies of a token.
func (c *readCache) invalidatePolicies(tokenID string) {
	if c == nil {
		return
	}
	c.policies.invalidate(tokenID)
}

// rrsetKey identifies an RRset within its domain.
type rrsetKey struct {
	subname, rrtype string
}

func newRRsetKey(subname, rrtype string) rrsetKey {
	return rrsetKey{subname: rrsetSubnameForBody(subname), rrtype: rrtype}
}

// listingCache caches complete listings of one type of object. Each listing is
// identified by a scope: the parent object, such as the domain of an RRset, or ""
// for collections that belong to the account.
type listingCache[K comparable, T any] struct {
	list  func(ctx context.Context, scope string) ([]T, error) // asks the API
	key   func(*T) K                                           // identifies an object within its listing
	clone func(T) T                                            // protects cached objects from changes by callers

	mu       sync.Mutex
	listings map[string]*listing[K, T]
}

// listing is a single, possibly not yet retrieved, listing.
//
// A listing is never reset. Invalidating it removes it from its listingCache, so
// a request that is still in flight at that time can't bring back old data.
type listing[K comparable, T any] struct {
	// retrieving is held while the listing is being retrieved. Concurrent readers
	// wait for the result instead of sending the same request. It's a channel
	// rather than a mutex so that waiting ends when the context is cancelled.
	retrieving chan struct{}

	// The fields below are guarded by retrieving.
	done  bool
	err   error // set if the API refused to list the collection
	items []T
	index map[K]int // key -> position in items
}

// get returns the object with the given key. The object is not found if the
// listing doesn't contain it or if the API refused to list the collection. In both
// cases the caller must ask the API for the object itself.
func (c *listingCache[K, T]) get(ctx context.Context, scope string, key K) (item T, found bool, err error) {
	l, err := c.retrieve(ctx, scope)
	if err != nil {
		return item, false, err
	}
	i, found := l.index[key]
	if !found {
		tflog.Debug(ctx, "not in read cache, asking the API", map[string]any{
			"scope": scope,
			"key":   fmt.Sprint(key),
		})
		return item, false, nil
	}
	return c.clone(l.items[i]), true, nil
}

// all returns the whole listing in the order the API returned it.
func (c *listingCache[K, T]) all(ctx context.Context, scope string) ([]T, error) {
	l, err := c.retrieve(ctx, scope)
	if err != nil {
		return nil, err
	}
	if l.err != nil {
		return nil, l.err
	}
	items := make([]T, len(l.items))
	for i := range l.items {
		items[i] = c.clone(l.items[i])
	}
	return items, nil
}

// retrieve returns the listing of the given scope, asking the API if it isn't cached.
//
// If the API answered with an error, that answer is cached in listing.err, so
// that reads of single objects don't try to list the collection again and again.
// Any other error, such as a cancelled context or an exhausted rate limit, is
// returned and not cached.
func (c *listingCache[K, T]) retrieve(ctx context.Context, scope string) (*listing[K, T], error) {
	l := c.listing(scope)

	select {
	case l.retrieving <- struct{}{}:
		defer func() { <-l.retrieving }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	if l.done {
		return l, nil
	}

	items, err := c.list(ctx, scope)
	if err != nil {
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			return nil, err
		}
		l.err = err
		l.done = true
		return l, nil
	}

	l.items = items
	l.index = make(map[K]int, len(items))
	for i := range items {
		l.index[c.key(&items[i])] = i
	}
	l.done = true
	return l, nil
}

func (c *listingCache[K, T]) listing(scope string) *listing[K, T] {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.listings[scope]
	if !ok {
		l = &listing[K, T]{retrieving: make(chan struct{}, 1)}
		if c.listings == nil {
			c.listings = make(map[string]*listing[K, T])
		}
		c.listings[scope] = l
	}
	return l
}

// invalidate drops the listing of the given scope.
func (c *listingCache[K, T]) invalidate(scope string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.listings, scope)
}

// clear drops all listings.
func (c *listingCache[K, T]) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listings = nil
}
