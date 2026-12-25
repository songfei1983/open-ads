package config_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
)

const (
	testSeatSecretA = "seat-a-secret-0123456789abcdefghijklmnopqrstuvwxyz"
	testSeatSecretB = "seat-b-secret-zyxwvutsrqponmlkjihgfedcba9876543210"
)

func TestLoadParsesInboundSeats(t *testing.T) {
	seats := fmt.Sprintf(`[
		{"seat_id":"seat-a","api_key":%q,"allowed_cidrs":["203.0.113.7","2001:db8::/32"]},
		{"seat_id":"seat_b","api_key":%q}
	]`, testSeatSecretA, testSeatSecretB)
	t.Setenv("DSP_INBOUND_SEATS", seats)
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	if len(cfg.InboundSeats) != 2 {
		t.Fatalf("expected 2 seats, got %d", len(cfg.InboundSeats))
	}
	first := cfg.InboundSeats[0]
	if first.SeatID != "seat-a" || first.APIKey != testSeatSecretA {
		t.Fatalf("unexpected first seat: %+v", first)
	}
	if len(first.AllowedCIDRs) != 2 || first.AllowedCIDRs[0] != "203.0.113.7/32" || first.AllowedCIDRs[1] != "2001:db8::/32" {
		t.Fatalf("CIDRs were not canonicalized: %#v", first.AllowedCIDRs)
	}
	if len(first.AllowedNets) != 2 || !first.AllowedNets[0].Contains([]byte{203, 0, 113, 7}) {
		t.Fatalf("expected compiled IPv4 allowlist: %#v", first.AllowedNets)
	}
	if len(cfg.InboundSeats[1].AllowedCIDRs) != 0 || len(cfg.InboundSeats[1].AllowedNets) != 0 {
		t.Fatalf("expected second seat to have no CIDR restriction")
	}
	if cfg.InboundSignatureTTL != 300*time.Second {
		t.Fatalf("expected default inbound signature TTL 300s, got %v", cfg.InboundSignatureTTL)
	}
}

func TestLoadRejectsInvalidInboundSeats(t *testing.T) {
	secret := `"` + testSeatSecretA + `"`
	cases := []struct {
		name string
		raw  string
	}{
		{"not json", "nope"},
		{"empty array", "[]"},
		{"empty seat", `[{"seat_id":"","api_key":` + secret + `}]`},
		{"invalid seat characters", `[{"seat_id":"seat a","api_key":` + secret + `}]`},
		{"short secret", `[{"seat_id":"seat-a","api_key":"too-short"}]`},
		{"duplicate seat", `[{"seat_id":"seat-a","api_key":` + secret + `},{"seat_id":"seat-a","api_key":` + secret + `}]`},
		{"duplicate secret", `[{"seat_id":"seat-a","api_key":` + secret + `},{"seat_id":"seat-b","api_key":` + secret + `}]`},
		{"bad cidr", `[{"seat_id":"seat-a","api_key":` + secret + `,"allowed_cidrs":["203.0.113.0/99"]}]`},
		{"empty cidr entry", `[{"seat_id":"seat-a","api_key":` + secret + `,"allowed_cidrs":[""]}]`},
		{"unknown field", `[{"seat_id":"seat-a","api_key":` + secret + `,"unknown":true}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DSP_INBOUND_SEATS", tc.raw)
			if _, err := config.Load(); err == nil {
				t.Fatalf("expected config load to reject %s", tc.name)
			}
		})
	}
}

func TestLoadInboundSignatureTTLValidation(t *testing.T) {
	t.Setenv("DSP_INBOUND_SIGNATURE_TTL_SECONDS", "0")
	if _, err := config.Load(); err == nil {
		t.Fatal("expected non-positive TTL to fail")
	}
	t.Setenv("DSP_INBOUND_SIGNATURE_TTL_SECONDS", "3601")
	if _, err := config.Load(); err == nil {
		t.Fatal("expected TTL above one hour to fail")
	}
	t.Setenv("DSP_INBOUND_SIGNATURE_TTL_SECONDS", "45")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("load valid TTL: %v", err)
	}
	if cfg.InboundSignatureTTL != 45*time.Second {
		t.Fatalf("expected 45s TTL, got %v", cfg.InboundSignatureTTL)
	}
}

func TestLoadProductionRequiresInboundSeats(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "DSP_INBOUND_SEATS") {
		t.Fatalf("expected production to require DSP_INBOUND_SEATS, got %v", err)
	}
	t.Setenv("DSP_INBOUND_SEATS", fmt.Sprintf(`[{"seat_id":"seat-a","api_key":%q}]`, testSeatSecretA))
	if _, err := config.Load(); err != nil {
		t.Fatalf("production config with seat should load: %v", err)
	}
}
