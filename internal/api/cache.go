// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"fmt"
	"net/http"
	"sync"
)

// cache lists tokens and policies once per run, since fetching each one on its own
// exhausts deSEC rate limits.
type cache struct {
	mu       sync.Mutex
	tokens   map[string]Token
	policies map[string]map[string]TokenPolicy
}

func (k *cache) clear() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.tokens = nil
	k.policies = nil
}

// GetToken retrieves a token by its ID.
// Note: the response does not include the token's secret value.
func (c *Client) GetToken(ctx context.Context, id string) (*Token, error) {
	c.cache.mu.Lock()
	defer c.cache.mu.Unlock()

	if c.cache.tokens == nil {
		tokens, err := c.ListTokens(ctx)
		if err != nil {
			return nil, err
		}
		c.cache.tokens = make(map[string]Token, len(tokens))
		for _, t := range tokens {
			c.cache.tokens[t.ID] = t
		}
	}

	t, ok := c.cache.tokens[id]
	if !ok {
		return nil, fmt.Errorf("getting token %q: %w", id, &APIError{StatusCode: http.StatusNotFound})
	}
	return &t, nil
}

// GetTokenPolicy retrieves a specific policy for the given token.
func (c *Client) GetTokenPolicy(ctx context.Context, tokenID, policyID string) (*TokenPolicy, error) {
	c.cache.mu.Lock()
	defer c.cache.mu.Unlock()

	if c.cache.policies == nil {
		c.cache.policies = make(map[string]map[string]TokenPolicy)
	}
	if c.cache.policies[tokenID] == nil {
		policies, err := c.ListTokenPolicies(ctx, tokenID)
		if err != nil {
			return nil, err
		}
		c.cache.policies[tokenID] = make(map[string]TokenPolicy, len(policies))
		for _, p := range policies {
			c.cache.policies[tokenID][p.ID] = p
		}
	}

	p, ok := c.cache.policies[tokenID][policyID]
	if !ok {
		return nil, fmt.Errorf("getting token policy %q for token %q: %w", policyID, tokenID, &APIError{StatusCode: http.StatusNotFound})
	}
	return &p, nil
}
