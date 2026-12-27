// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Account represents the deSEC account that the API token belongs to.
type Account struct {
	Created                string `json:"created"`
	DomainsUnderManagement int64  `json:"domains_under_management"`
	Email                  string `json:"email"`
	ID                     string `json:"id"`
	LimitDomains           int64  `json:"limit_domains"`
	OutreachPreference     bool   `json:"outreach_preference"`
	// SecureDomains is nil if the server doesn't report it, e.g. an older desec-stack.
	SecureDomains *int64 `json:"secure_domains"`
}

// GetAccount retrieves the account that the API token belongs to. The token
// needs the perm_manage_tokens permission.
func (c *Client) GetAccount(ctx context.Context) (*Account, error) {
	resp, err := c.do(ctx, http.MethodGet, "/auth/account/", nil)
	if err != nil {
		return nil, fmt.Errorf("getting account: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if err := checkResponse(resp, http.StatusOK); err != nil {
		return nil, fmt.Errorf("getting account: %w", err)
	}

	var account Account
	if err := json.NewDecoder(resp.Body).Decode(&account); err != nil {
		return nil, fmt.Errorf("decoding get account response: %w", err)
	}
	return &account, nil
}
