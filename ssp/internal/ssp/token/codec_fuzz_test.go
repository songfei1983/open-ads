package token_test

import (
	"encoding/base64"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

func fuzzCodec(f *testing.F, keyByte byte) *token.Codec {
	f.Helper()
	codec, err := token.NewCodec([]byte(strings.Repeat(string(keyByte), 32)), 3)
	if err != nil {
		f.Fatal(err)
	}
	return codec
}

// Browser event tokens authorize financial writes. Every authenticated claim
// must survive a round trip, while changed wire bytes, keys and audiences must
// fail before publishing any claims to the caller.
func FuzzTokenRoundTripAndAuthentication(f *testing.F) {
	codec, otherKey := fuzzCodec(f, 'k'), fuzzCodec(f, 'x')
	f.Add("auction-1", int64(4200000), uint16(0))
	f.Add("\x00\xff\n\"\\", int64(-1), uint16(65535))
	f.Fuzz(func(t *testing.T, auction string, amount int64, mutation uint16) {
		if len(auction) > 4096 {
			t.Skip()
		}
		claims := token.EventClaims{TenantID: "tenant", AuctionID: strings.ToValidUTF8(auction, "\ufffd"), BidID: "bid", ImpID: "1", BidCPMMicros: amount, Currency: "USD", ExpiresAt: time.Unix(1800000000, 0).UTC()}
		sealed, err := codec.Seal(token.AudienceEvent, claims)
		if err != nil {
			t.Fatal(err)
		}
		var opened token.EventClaims
		if err := codec.Open(token.AudienceEvent, sealed, &opened); err != nil || !reflect.DeepEqual(opened, claims) {
			t.Fatalf("claims changed during token round trip: %v", err)
		}
		wire, err := base64.RawURLEncoding.DecodeString(sealed)
		if err != nil {
			t.Fatal(err)
		}
		wire[int(mutation)%len(wire)] ^= 1 << (mutation % 8)
		tampered := base64.RawURLEncoding.EncodeToString(wire)
		for _, attempt := range []struct {
			codec    *token.Codec
			audience string
			value    string
		}{{codec, token.AudienceSupplyEvent, sealed}, {otherKey, token.AudienceEvent, sealed}, {codec, token.AudienceEvent, tampered}} {
			sentinel := token.EventClaims{TenantID: "unchanged"}
			got := sentinel
			if err := attempt.codec.Open(attempt.audience, attempt.value, &got); err == nil {
				t.Fatal("unauthenticated token was accepted")
			}
			if !reflect.DeepEqual(got, sentinel) {
				t.Fatal("unauthenticated token exposed claims")
			}
		}
	})
}

// Exercise the externally supplied wire parser as well as generated valid
// tokens; malformed base64, headers, nonces and ciphertext must never panic.
func FuzzTokenOpen(f *testing.F) {
	codec := fuzzCodec(f, 'k')
	for _, seed := range []string{"", "!not-base64!", "AQ", "AQM", "AQMAAAAAAAAAAAAAAAA"} {
		f.Add(seed)
	}
	sealed, err := codec.Seal(token.AudienceEvent, token.EventClaims{TenantID: "tenant", AuctionID: "auction"})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sealed)
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 16384 {
			t.Skip()
		}
		var opened token.EventClaims
		if err := codec.Open(token.AudienceEvent, input, &opened); err != nil {
			return
		}
		// A successfully parsed event bearer must still be bound to its audience.
		var other token.EventClaims
		if err := codec.Open(token.AudienceSupplyEvent, input, &other); err == nil {
			t.Fatal("event token also authorized the supply audience")
		}
	})
}
