// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

const (
	expiresAtDescription       = "Timestamp in ISO 8601 format at which the token reaches its `max_age` (`created` + `max_age`), or `null` if `max_age` is not set. Does not take `max_unused_period` into account, see `unused_expires_at`."
	unusedExpiresAtDescription = "Timestamp in ISO 8601 format at which the token expires if it is not used again (`last_used` + `max_unused_period`, or `created` + `max_unused_period` if it has never been used), or `null` if `max_unused_period` is not set. Moves forward whenever the token is used."
)

// addDuration adds a deSEC duration string to t.
func addDuration(t time.Time, duration string) (time.Time, error) {
	d, err := parseTokenDuration(duration)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC().AddDate(0, 0, d.days).Add(d.clock), nil
}

// tokenExpiry computes the expires_at and unused_expires_at attributes, which
// deSEC does not return itself. The calculation mirrors the one behind is_valid.
//
// The values are purely informational, so failing to compute one results in a
// warning and a null value rather than making the token unreadable.
func tokenExpiry(t *api.Token) (expiresAt, unusedExpiresAt types.String, diags diag.Diagnostics) {
	compute := func(attribute, start string, duration *string) types.String {
		if duration == nil {
			return types.StringNull()
		}
		startTime, err := time.Parse(time.RFC3339Nano, start)
		if err == nil {
			var expiry time.Time
			if expiry, err = addDuration(startTime, *duration); err == nil {
				return types.StringValue(expiry.Format(time.RFC3339Nano))
			}
		}
		diags.AddWarning(
			"Unable to Compute Token Expiry",
			fmt.Sprintf("The attribute %q of token %q is set to null: %s", attribute, t.ID, err),
		)
		return types.StringNull()
	}

	lastActive := t.Created
	if t.LastUsed != nil {
		lastActive = *t.LastUsed
	}

	expiresAt = compute("expires_at", t.Created, t.MaxAge)
	unusedExpiresAt = compute("unused_expires_at", lastActive, t.MaxUnusedPeriod)
	return expiresAt, unusedExpiresAt, diags
}
