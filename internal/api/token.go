// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Token represents a deSEC API authentication token.
type Token struct {
	ID               string   `json:"id"`
	Created          string   `json:"created"`
	LastUsed         *string  `json:"last_used"`
	Owner            string   `json:"owner"`
	UserOverride     *string  `json:"user_override"`
	MFA              *bool    `json:"mfa"`
	MaxAge           *string  `json:"max_age"`
	MaxUnusedPeriod  *string  `json:"max_unused_period"`
	Name             string   `json:"name"`
	PermCreateDomain bool     `json:"perm_create_domain"`
	PermDeleteDomain bool     `json:"perm_delete_domain"`
	PermManageTokens bool     `json:"perm_manage_tokens"`
	AllowedSubnets   []string `json:"allowed_subnets"`
	AutoPolicy       bool     `json:"auto_policy"`
	IsValid          bool     `json:"is_valid"`
	// Secret is the token's secret value. Only present in the create response;
	// subsequent GET requests do not return it.
	Secret string `json:"token,omitempty"`
}

// CreateTokenOptions are the body parameters for CreateToken.
// Fields are omitted from the request when nil, allowing the API to apply its defaults.
// An empty, non-nil AllowedSubnets is sent as is: it denies access from everywhere.
type CreateTokenOptions struct {
	Name             *string  `json:"name,omitempty"`
	PermCreateDomain *bool    `json:"perm_create_domain,omitempty"`
	PermDeleteDomain *bool    `json:"perm_delete_domain,omitempty"`
	PermManageTokens *bool    `json:"perm_manage_tokens,omitempty"`
	AllowedSubnets   []string `json:"allowed_subnets,omitzero"`
	AutoPolicy       *bool    `json:"auto_policy,omitempty"`
	MaxAge           *string  `json:"max_age,omitempty"`
	MaxUnusedPeriod  *string  `json:"max_unused_period,omitempty"`
}

// UpdateTokenOptions are the body parameters for UpdateToken.
// Fields are omitted from the request when nil, allowing the API to apply its defaults.
// An empty, non-nil AllowedSubnets is sent as is: it denies access from everywhere.
// MaxAge and MaxUnusedPeriod are always included (never omitempty) so that sending
// null explicitly clears them on the server.
type UpdateTokenOptions struct {
	Name             *string  `json:"name,omitempty"`
	PermCreateDomain *bool    `json:"perm_create_domain,omitempty"`
	PermDeleteDomain *bool    `json:"perm_delete_domain,omitempty"`
	PermManageTokens *bool    `json:"perm_manage_tokens,omitempty"`
	AllowedSubnets   []string `json:"allowed_subnets,omitzero"`
	AutoPolicy       *bool    `json:"auto_policy,omitempty"`
	MaxAge           *string  `json:"max_age"`
	MaxUnusedPeriod  *string  `json:"max_unused_period"`
}

// CreateToken creates a new API token with the given configuration.
// The returned Token includes the secret value in the Secret field,
// which is only available at creation time.
func (c *Client) CreateToken(ctx context.Context, opts CreateTokenOptions) (*Token, error) {
	defer c.cache.invalidateTokens()

	resp, err := c.do(ctx, http.MethodPost, "/auth/tokens/", opts)
	if err != nil {
		return nil, fmt.Errorf("creating token: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusCreated); err != nil {
		return nil, fmt.Errorf("creating token: %w", err)
	}

	var token Token
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return nil, fmt.Errorf("decoding create token response: %w", err)
	}
	return &token, nil
}

// GetToken retrieves a token by its ID.
// Note: the response does not include the token's secret value.
// With the read cache enabled, it's looked up in the listing of all tokens first.
func (c *Client) GetToken(ctx context.Context, id string) (*Token, error) {
	if c.cache != nil {
		token, found, err := c.cache.tokens.get(ctx, "", id)
		if err != nil {
			return nil, fmt.Errorf("getting token %q: %w", id, err)
		}
		if found {
			return &token, nil
		}
	}

	resp, err := c.do(ctx, http.MethodGet, "/auth/tokens/"+url.PathEscape(id)+"/", nil)
	if err != nil {
		return nil, fmt.Errorf("getting token %q: %w", id, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, fmt.Errorf("getting token %q: %w", id, err)
	}

	var token Token
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return nil, fmt.Errorf("decoding get token response: %w", err)
	}
	return &token, nil
}

// ListTokens retrieves all tokens for the authenticated account.
func (c *Client) ListTokens(ctx context.Context) ([]Token, error) {
	tokens, err := listAll[Token]("/auth/tokens/", nil, func(path string) (*http.Response, error) {
		return c.do(ctx, http.MethodGet, path, nil)
	})
	if err != nil {
		return nil, fmt.Errorf("listing tokens: %w", err)
	}
	return tokens, nil
}

// UpdateToken modifies an existing token by its ID.
// Note: the response does not include the token's secret value.
func (c *Client) UpdateToken(ctx context.Context, id string, opts UpdateTokenOptions) (*Token, error) {
	defer c.cache.invalidateTokens()
	// Enabling auto_policy creates a default policy if the token has none.
	defer c.cache.invalidatePolicies(id)

	resp, err := c.do(ctx, http.MethodPatch, "/auth/tokens/"+url.PathEscape(id)+"/", opts)
	if err != nil {
		return nil, fmt.Errorf("updating token %q: %w", id, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, fmt.Errorf("updating token %q: %w", id, err)
	}

	var token Token
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return nil, fmt.Errorf("decoding update token response: %w", err)
	}
	return &token, nil
}

// DeleteToken deletes a token by its ID.
// Returns nil even if the token was not found (the API returns 204 in both cases).
func (c *Client) DeleteToken(ctx context.Context, id string) error {
	defer c.cache.invalidateTokens()
	defer c.cache.invalidatePolicies(id)

	resp, err := c.do(ctx, http.MethodDelete, "/auth/tokens/"+url.PathEscape(id)+"/", nil)
	if err != nil {
		return fmt.Errorf("deleting token %q: %w", id, err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusNoContent); err != nil {
		return fmt.Errorf("deleting token %q: %w", id, err)
	}
	return nil
}
