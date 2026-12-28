package token_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

func testCodec(t *testing.T) *token.Codec {
	t.Helper()
	codec, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 3)
	if err != nil {
		t.Fatal(err)
	}
	return codec
}

func TestSealOpenRoundTrip(t *testing.T) {
	codec := testCodec(t)
	claims := token.EventClaims{TenantID: "t", AuctionID: "a", BidID: "b", ImpID: "1",
		Currency: "USD", ExpiresAt: time.Now().Add(time.Minute)}
	sealed, err := codec.Seal(token.AudienceEvent, claims)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	// Random ciphertext can contain short strings such as a currency code.
	if bytes.Contains(wire, payload) {
		t.Fatal("token must not expose claims in plaintext")
	}
	var opened token.EventClaims
	if err := codec.Open(token.AudienceEvent, sealed, &opened); err != nil {
		t.Fatal(err)
	}
	if opened.AuctionID != "a" || opened.Currency != "USD" {
		t.Fatalf("unexpected claims: %+v", opened)
	}
}

func TestOpenRejectsWrongAudienceAndTampering(t *testing.T) {
	codec := testCodec(t)
	sealed, err := codec.Seal(token.AudienceRender, token.RenderClaims{TenantID: "t", CreativeID: "c"})
	if err != nil {
		t.Fatal(err)
	}
	var claims token.RenderClaims
	if err := codec.Open(token.AudienceClick, sealed, &claims); err == nil {
		t.Fatal("expected audience mismatch to fail")
	}
	wire, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil {
		t.Fatal(err)
	}
	wire[len(wire)-1] ^= 1
	tampered := base64.RawURLEncoding.EncodeToString(wire)
	if err := codec.Open(token.AudienceRender, tampered, &claims); err == nil {
		t.Fatal("expected tampered token to fail")
	}
}

func TestOpenRejectsUnknownKeyVersion(t *testing.T) {
	codec := testCodec(t)
	sealed, err := codec.Seal(token.AudienceClick, token.ClickClaims{TenantID: "t"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 4)
	if err != nil {
		t.Fatal(err)
	}
	var claims token.ClickClaims
	if err := other.Open(token.AudienceClick, sealed, &claims); err == nil {
		t.Fatal("expected key version mismatch")
	}
}

func TestClaimsExpiry(t *testing.T) {
	claims := token.RenderClaims{ExpiresAt: time.Now().Add(-time.Second)}
	if !claims.Expired(time.Now().UTC()) {
		t.Fatal("expected expired claims")
	}
}

func TestExpiryBoundaryAndEventIdentity(t *testing.T) {
	end := time.Unix(1234, 0)
	event := token.EventClaims{TenantID: "tenant", AuctionID: "auction", BidID: "bid", ImpID: "imp", ExpiresAt: end}
	if got := event.EventKey(); got != "tenant|auction|bid|imp" {
		t.Fatalf("event key %q", got)
	}
	for _, claims := range []interface{ Expired(time.Time) bool }{event, token.RenderClaims{ExpiresAt: end}, token.ClickClaims{ExpiresAt: end}} {
		if claims.Expired(end.Add(-time.Nanosecond)) || !claims.Expired(end) || !claims.Expired(end.Add(time.Nanosecond)) {
			t.Errorf("%T expiry must be exclusive", claims)
		}
	}
}

func TestInvalidCodecAndClaims(t *testing.T) {
	for _, tc := range []struct {
		size    int
		version uint32
	}{{31, 1}, {33, 1}, {32, 0}, {32, 256}} {
		if _, err := token.NewCodec(make([]byte, tc.size), tc.version); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
	var disabled *token.Codec
	var claims token.ClickClaims
	if _, err := disabled.Seal(token.AudienceClick, claims); err == nil || disabled.Open(token.AudienceClick, "", &claims) == nil {
		t.Fatal("disabled codec accepted operation")
	}
	codec := testCodec(t)
	claims.ExpiresAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if raw, err := codec.Seal(token.AudienceClick, claims); err == nil || raw != "" {
		t.Fatal("issued token with invalid timestamp")
	}
	raw, err := codec.Seal(token.AudienceClick, map[string]int{"tenant_id": 1})
	if err != nil {
		t.Fatal(err)
	}
	if codec.Open(token.AudienceClick, raw, &claims) == nil {
		t.Fatal("accepted numeric tenant")
	}
}

func TestMalformedEnvelopePreservesTarget(t *testing.T) {
	codec := testCodec(t)
	enc := base64.RawURLEncoding.EncodeToString
	for _, raw := range []string{"!", enc([]byte{1}), enc([]byte{2, 3}), enc([]byte{1, 3, 0})} {
		target := token.ClickClaims{TenantID: "unchanged"}
		if err := codec.Open(token.AudienceClick, raw, &target); err == nil || target.TenantID != "unchanged" {
			t.Errorf("invalid envelope %q accepted or changed claims", raw)
		}
	}
}
