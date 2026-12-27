// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package fake

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/timofurrer/terraform-provider-desec/internal/txtrdata"
)

var (
	svcParamRe     = regexp.MustCompile(`\b(mandatory|alpn|port|ipv4hint|ipv6hint)="([^"]*)"`)
	caaRe          = regexp.MustCompile(`^(\d+ \w+) ([^"\s]+)$`)
	wholeSecondsRe = regexp.MustCompile(`^\d+$`)
	clockRe        = regexp.MustCompile(`^(\d+):(\d{2}):(\d{2})$`)
)

// canonicalRecords mimics deSEC's canonicalization of record values. It covers
// the common differences between what users write and what deSEC returns.
func canonicalRecords(rrtype string, records []string) []string {
	out := make([]string, len(records))
	for i, r := range records {
		out[i] = canonicalRecord(rrtype, r)
	}
	return out
}

func canonicalRecord(rrtype, r string) string {
	switch rrtype {
	case "TXT", "SPF":
		// Character-strings longer than 255 bytes are split into multiple
		// character-strings within the same record.
		if strs, err := txtrdata.Parse(r); err == nil {
			return txtrdata.Format(txtrdata.Split(strs))
		}
	case "AAAA":
		if addr, err := netip.ParseAddr(r); err == nil {
			return addr.String()
		}
	case "TLSA", "SMIMEA", "SSHFP", "DS", "CDS":
		return strings.ToLower(r)
	case "CAA":
		return caaRe.ReplaceAllString(r, `$1 "$2"`)
	case "HTTPS", "SVCB":
		return svcParamRe.ReplaceAllString(r, "$1=$2")
	case "LOC":
		// The size and precision fields are always present.
		if len(strings.Fields(r)) == 9 {
			return r + " 1.00m 10000.00m 10.00m"
		}
	}
	return r
}

// canonicalSubnets mimics that deSEC returns IP addresses as subnets.
func canonicalSubnets(subnets []string) []string {
	out := make([]string, len(subnets))
	for i, s := range subnets {
		out[i] = s
		if addr, err := netip.ParseAddr(s); err == nil {
			out[i] = netip.PrefixFrom(addr, addr.BitLen()).String()
		}
	}
	return out
}

// canonicalDuration mimics that deSEC returns durations with days split off.
func canonicalDuration(s *string) *string {
	if s == nil {
		return nil
	}
	var d time.Duration
	if wholeSecondsRe.MatchString(*s) {
		d, _ = time.ParseDuration(*s + "s")
	} else if m := clockRe.FindStringSubmatch(*s); m != nil {
		d, _ = time.ParseDuration(m[1] + "h" + m[2] + "m" + m[3] + "s")
	} else {
		return s
	}
	secs := int(d.Seconds())
	out := fmt.Sprintf("%02d:%02d:%02d", secs%86400/3600, secs%3600/60, secs%60)
	if days := secs / 86400; days > 0 {
		out = fmt.Sprintf("%d %s", days, out)
	}
	return &out
}
