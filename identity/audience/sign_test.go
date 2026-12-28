package audience

import (
	"strings"
	"testing"
	"time"
)

func TestTenantEnvelopeWindow(t *testing.T) {
	key := strings.Repeat("k", 32)
	now := time.Unix(1700000000, 0)
	body := []byte(`{"segments":["sports"]}`)
	const tenant = "018f7a3b2c9d7e1fa3b4c5d6e7f89010"
	signed := Sign(key, "018F7A3B-2C9D-7E1F-A3B4-C5D6E7F89010", body, now)
	for _, delta := range []int{-6, -5, 0, 5, 6} {
		if Verify(key, tenant, body, signed, now.Add(time.Duration(delta)*time.Second)) != (delta >= -5 && delta <= 5) {
			t.Errorf("unexpected decision at %ds", delta)
		}
	}
	for _, tc := range []struct {
		tenant, header string
		body           []byte
	}{
		{"other", signed, body}, {tenant, signed, []byte("{}")}, {tenant, "missing", body}, {tenant, "bad.time", body},
	} {
		if Verify(key, tc.tenant, tc.body, tc.header, now) {
			t.Error("accepted invalid envelope")
		}
	}
	if Sign(key[:31], tenant, body, now) != "" || Sign(key, "", body, now) != "" {
		t.Error("signed without required credentials or tenant")
	}
}

func TestSegmentIdentifierLimits(t *testing.T) {
	for id, want := range map[string]bool{"": false, "_topic": false, "a.b:c-1_2": true, "a/b": false, strings.Repeat("a", 128): true, strings.Repeat("a", 129): false} {
		if Valid(id) != want {
			t.Errorf("Valid(%q) want %t", id, want)
		}
	}
}
