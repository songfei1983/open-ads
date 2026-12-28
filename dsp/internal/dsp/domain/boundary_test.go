package domain_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

func TestCPMIntegerBoundaries(t *testing.T) {
	for _, tc := range []struct {
		price    domain.Micros
		quantity int64
		want     domain.Micros
	}{
		{math.MaxInt64, 0, 0}, {0, math.MaxInt64, 0}, {499, 1, 0}, {500, 1, 0}, {501, 1, 1},
		{750, 2, 2}, {1250, 2, 2}, {math.MaxInt64, 1, 9223372036854776},
		{9007199254741499, 1, 9007199254741},
	} {
		got, err := domain.CalculateSpendFromCPM(tc.price, tc.quantity)
		if err != nil || got != tc.want {
			t.Errorf("%+v: %d %v", tc, got, err)
		}
	}
	if n, err := domain.CalculateSpendFromCPM(-1, 0); n != 0 || !errors.Is(err, domain.ErrNegativeAmount) {
		t.Fatal(n, err)
	}
	if n, err := domain.CalculateSpendFromCPM(1, -1); n != 0 || err == nil {
		t.Fatal(n, err)
	}
}

func TestHalfEvenTies(t *testing.T) {
	for input, want := range map[float64]int64{-2.5: -2, -1.5: -2, -0.5: 0, 0.5: 0, 1.5: 2, 2.5: 2, math.Nextafter(0.5, 0): 0, math.Nextafter(0.5, 1): 1} {
		if got := domain.RoundHalfEven(input); got != want {
			t.Errorf("%v rounded to %d, want %d", input, got, want)
		}
	}
}

func TestInvalidIdentityAndVersion(t *testing.T) {
	for _, s := range []string{"", strings.Repeat("a", 31), strings.Repeat("A", 32), strings.Repeat("0", 31) + "g"} {
		if _, err := domain.TimestampFromUUIDv7(s); !errors.Is(err, domain.ErrInvalidUUID) {
			t.Errorf("%q: %v", s, err)
		}
	}
	for _, s := range []string{"", "1"} {
		if domain.ValidateVersion(s) == nil {
			t.Errorf("accepted version %q", s)
		}
	}
	if err := domain.ValidateVersion("1.0"); err != nil {
		t.Fatal(err)
	}
}

func TestVideoMetadataBindsPublishedDocument(t *testing.T) {
	c := domain.VideoCreative{ID: "ad", Title: "A & B", MediaURL: "https://cdn.example.test/a.mp4", ImpressionURL: "https://ads.example.test/imp", ClickURL: "https://shop.example.test:8443/offer", Width: 640, Height: 360, Duration: 30}
	doc, err := c.Document()
	if err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(doc))
	for _, tenant := range []string{strings.Repeat("a", 32), strings.Repeat("b", 32)} {
		m, err := c.Metadata(tenant)
		if err != nil || m.Hash != hash || m.AssetRef != "as:"+tenant+":"+hash || m.Host != "shop.example.test" || m.LandingURL != c.ClickURL || m.Width != 640 || m.Height != 360 || m.MIMEType != "video/mp4" {
			t.Fatalf("metadata=%+v err=%v", m, err)
		}
	}
	invalid := c
	invalid.Duration = 0
	if _, err := invalid.Metadata("tenant"); err == nil {
		t.Fatal("accepted zero duration")
	}
	invalid = c
	invalid.ClickURL = ""
	if _, err := invalid.Metadata("tenant"); err == nil {
		t.Fatal("accepted missing click URL")
	}
}
