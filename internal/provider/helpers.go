// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"codeberg.org/miekg/dns"
	"codeberg.org/miekg/dns/svcb"
	"codeberg.org/miekg/dns/svcb/svcbutil"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/timofurrer/terraform-provider-desec/internal/txtrdata"
)

func parseInt64(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

// nullableString converts a types.String to a *string suitable for API calls.
// Null or unknown values become nil.
func nullableString(s types.String) *string {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	v := s.ValueString()
	return &v
}

// nullableBool converts a types.Bool to a *bool suitable for API calls.
// Null or unknown values become nil.
func nullableBool(b types.Bool) *bool {
	if b.IsNull() || b.IsUnknown() {
		return nil
	}
	v := b.ValueBool()
	return &v
}

// maxTTL is the highest TTL that deSEC accepts, which is one day. The lowest one
// depends on the domain.
const maxTTL = 86400

// canonicalRecord returns a comparison key for a single record value of the
// given type. deSEC returns records in its own presentation format, e.g. with
// compressed IPv6 addresses, lowercase digests or unquoted SVCB parameters.
// Two records are the same if their DNS wire format is. A record that can't be
// parsed is compared literally.
//
// For TXT-like records the key also accounts for deSEC splitting
// character-strings longer than 255 bytes into multiple strings.
func canonicalRecord(rrtype, record string) string {
	if txtrdata.IsTXTLike(rrtype) {
		return txtrdata.Canonical(record)
	}
	if wire, ok := recordWireFormat(rrtype, record); ok {
		return wire
	}
	return record
}

// recordWireFormat returns the DNS wire format of a single record.
func recordWireFormat(rrtype, record string) (string, bool) {
	if strings.ContainsAny(record, "\r\n") {
		return "", false // the parser would only look at the first line
	}
	rr, err := dns.New(". 0 IN " + rrtype + " " + record)
	if err != nil || rr == nil {
		return "", false
	}
	// The order of service parameters has no meaning, but packing requires them
	// to be sorted by key.
	switch rr := rr.(type) {
	case *dns.SVCB:
		sortSVCBPairs(rr.Value)
	case *dns.HTTPS:
		sortSVCBPairs(rr.Value)
	}
	msg := &dns.Msg{Answer: []dns.RR{rr}}
	if err := msg.Pack(); err != nil {
		return "", false
	}
	return string(msg.Data), true
}

func sortSVCBPairs(pairs []svcb.Pair) {
	slices.SortStableFunc(pairs, func(a, b svcb.Pair) int {
		return cmp.Compare(svcbutil.PairToKey(a), svcbutil.PairToKey(b))
	})
}

// recordsEquivalent reports whether a and b contain the same records
// (ignoring order) after canonicalization.
func recordsEquivalent(rrtype string, a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[string]int, len(a))
	for _, r := range a {
		counts[canonicalRecord(rrtype, r)]++
	}
	for _, r := range b {
		k := canonicalRecord(rrtype, r)
		if counts[k] == 0 {
			return false
		}
		counts[k]--
	}
	return true
}

// reconcileRecords returns prior if it is equivalent to actual, so that the
// user's original representation (e.g. an uncompressed IPv6 address) is kept
// in state. Otherwise actual is returned.
func reconcileRecords(rrtype string, prior, actual []string) []string {
	if prior != nil && recordsEquivalent(rrtype, prior, actual) {
		return prior
	}
	return actual
}
