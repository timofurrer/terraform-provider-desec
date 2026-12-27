// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const durationFormatDescription = "The format is `[DD] [[HH:]MM:]ss`, so a number on its own is in seconds."

// maxTokenDurationDays is the longest duration deSEC permits, which is 1000 years.
const maxTokenDurationDays = 365 * 1000

// durationRegexp matches the documented duration format of deSEC:
// `[DD] [[HH:]MM:]ss[.uuuuuu]`.
var durationRegexp = regexp.MustCompile(`^(?:(\d{1,6}) )?(?:(?:(\d{1,6}):)?(\d{1,8}):)?(\d{1,9}(?:\.\d{1,6})?)$`)

// tokenDuration is a parsed duration, with clock being less than a day.
//
// Days are kept separately because deSEC permits durations of up to 1000 years,
// which overflows time.Duration.
type tokenDuration struct {
	days  int
	clock time.Duration
}

func parseTokenDuration(s string) (tokenDuration, error) {
	m := durationRegexp.FindStringSubmatch(s)
	if m == nil {
		return tokenDuration{}, fmt.Errorf("unsupported duration %q", s)
	}

	var d tokenDuration
	if m[1] != "" {
		var err error
		if d.days, err = strconv.Atoi(m[1]); err != nil {
			return tokenDuration{}, fmt.Errorf("invalid days in duration %q: %w", s, err)
		}
	}

	const day = 24 * time.Hour
	for _, part := range []struct{ value, unit string }{{m[2], "h"}, {m[3], "m"}, {m[4], "s"}} {
		if part.value == "" {
			continue
		}
		v, err := time.ParseDuration(part.value + part.unit)
		if err != nil {
			return tokenDuration{}, fmt.Errorf("invalid time in duration %q: %w", s, err)
		}
		d.clock += v
		d.days += int(d.clock / day)
		d.clock %= day
	}
	return d, nil
}

// reconcileDuration returns prior if it is the same duration as actual, so that
// the user's notation is kept in state: deSEC returns "24:00:00" as "1 00:00:00".
func reconcileDuration(prior types.String, actual *string) types.String {
	if actual == nil {
		return types.StringNull()
	}
	if !prior.IsNull() && !prior.IsUnknown() {
		p, priorErr := parseTokenDuration(prior.ValueString())
		a, actualErr := parseTokenDuration(*actual)
		if priorErr == nil && actualErr == nil && p == a {
			return prior
		}
	}
	return types.StringValue(*actual)
}

// reconcileSubnets returns prior if it contains the same subnets as actual, so
// that the user's notation is kept in state: deSEC returns "192.0.2.1" as
// "192.0.2.1/32".
func reconcileSubnets(prior, actual []string) []string {
	if prior != nil && slices.EqualFunc(prior, actual, func(a, b string) bool {
		return canonicalSubnet(a) == canonicalSubnet(b)
	}) {
		return prior
	}
	return actual
}

func canonicalSubnet(s string) string {
	if addr, err := netip.ParseAddr(s); err == nil {
		return netip.PrefixFrom(addr, addr.BitLen()).String()
	}
	if prefix, err := netip.ParsePrefix(s); err == nil {
		return prefix.String()
	}
	return s
}

// durationValidator accepts the documented duration format of deSEC. The API
// understands a few more, but always returns this one.
type durationValidator struct{}

func (durationValidator) Description(_ context.Context) string {
	return "a duration in the format \"[DD] [[HH:]MM:]ss\" (e.g. \"30 00:00:00\" for 30 days) of at most 365000 days"
}

func (v durationValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v durationValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	d, err := parseTokenDuration(req.ConfigValue.ValueString())
	if err != nil || d.days > maxTokenDurationDays || (d.days == maxTokenDurationDays && d.clock > 0) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Duration",
			fmt.Sprintf("Expected %s, got: %q.", v.Description(ctx), req.ConfigValue.ValueString()))
	}
}
