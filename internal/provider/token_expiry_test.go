// Copyright Timo Furrer 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/timofurrer/terraform-provider-desec/internal/api"
)

func TestTokenExpiry(t *testing.T) {
	const created = "2026-01-01T10:00:00.250000Z"
	str := func(s string) *string { return &s }

	tests := map[string]struct {
		token        api.Token
		wantExpires  types.String
		wantUnused   types.String
		wantWarnings int
	}{
		"no limits": {
			token:       api.Token{Created: created},
			wantExpires: types.StringNull(),
			wantUnused:  types.StringNull(),
		},
		"days": {
			token:       api.Token{Created: created, MaxAge: str("90 00:00:00")},
			wantExpires: types.StringValue("2026-04-01T10:00:00.25Z"),
			wantUnused:  types.StringNull(),
		},
		"under one day": {
			token:       api.Token{Created: created, MaxAge: str("01:02:03")},
			wantExpires: types.StringValue("2026-01-01T11:02:03.25Z"),
			wantUnused:  types.StringNull(),
		},
		"fractional seconds": {
			token:       api.Token{Created: created, MaxAge: str("1 00:00:00.500000")},
			wantExpires: types.StringValue("2026-01-02T10:00:00.75Z"),
			wantUnused:  types.StringNull(),
		},
		"zero": {
			token:       api.Token{Created: created, MaxAge: str("00:00:00")},
			wantExpires: types.StringValue("2026-01-01T10:00:00.25Z"),
			wantUnused:  types.StringNull(),
		},
		"longer than time.Duration can hold": {
			token:       api.Token{Created: "2000-01-01T00:00:00Z", MaxAge: str("365000 00:00:00")},
			wantExpires: types.StringValue("2999-05-03T00:00:00Z"),
			wantUnused:  types.StringNull(),
		},
		"unused period of a never used token": {
			token:       api.Token{Created: created, MaxUnusedPeriod: str("7 00:00:00")},
			wantExpires: types.StringNull(),
			wantUnused:  types.StringValue("2026-01-08T10:00:00.25Z"),
		},
		"unused period of a used token": {
			token: api.Token{
				Created:         created,
				LastUsed:        str("2026-02-01T00:00:00Z"),
				MaxAge:          str("90 00:00:00"),
				MaxUnusedPeriod: str("7 00:00:00"),
			},
			wantExpires: types.StringValue("2026-04-01T10:00:00.25Z"),
			wantUnused:  types.StringValue("2026-02-08T00:00:00Z"),
		},
		"unsupported duration": {
			token:        api.Token{Created: created, MaxAge: str("P90D"), MaxUnusedPeriod: str("7 00:00:00")},
			wantExpires:  types.StringNull(),
			wantUnused:   types.StringValue("2026-01-08T10:00:00.25Z"),
			wantWarnings: 1,
		},
		"invalid timestamp": {
			token:        api.Token{Created: "yesterday", MaxAge: str("90 00:00:00")},
			wantExpires:  types.StringNull(),
			wantUnused:   types.StringNull(),
			wantWarnings: 1,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			expires, unused, diags := tokenExpiry(&tt.token)
			if !expires.Equal(tt.wantExpires) {
				t.Errorf("expires_at: got %s, want %s", expires, tt.wantExpires)
			}
			if !unused.Equal(tt.wantUnused) {
				t.Errorf("unused_expires_at: got %s, want %s", unused, tt.wantUnused)
			}
			if diags.HasError() || diags.WarningsCount() != tt.wantWarnings {
				t.Errorf("got diagnostics %v, want %d warnings and no errors", diags, tt.wantWarnings)
			}
		})
	}
}
