package config_test

import (
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
)

func TestTokenKeyVersionBounds(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		valid       bool
		want        uint32
	}{
		{"default", "", true, 1},
		{"minimum", "1", true, 1},
		{"maximum", "255", true, 255},
		{"zero", "0", false, 0},
		{"negative", "-1", false, 0},
		{"wire_overflow", "256", false, 0},
		{"uint32_overflow", "4294967296", false, 0},
		{"wrap_to_valid_version", "4294967297", false, 0},
		{"oversized", "18446744073709551616", false, 0},
		{"malformed", "not-a-number", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SSP_TOKEN_KEY_VERSION", tc.input)
			cfg, err := config.Load()
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				if cfg.TokenKeyVersion != tc.want {
					t.Fatalf("input=%q version=%d, want %d", tc.input, cfg.TokenKeyVersion, tc.want)
				}
			} else if err == nil {
				t.Fatalf("unsafe key version accepted: %q -> %d", tc.input, cfg.TokenKeyVersion)
			}
		})
	}
}
