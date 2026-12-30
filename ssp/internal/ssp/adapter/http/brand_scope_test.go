//go:build measurementlive && medialive && qualitylive && consentlive

package http_test

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

func TestSignedBrandReviewScope(t *testing.T) {
	pair := signedFrames(t, time.Now().UTC().Add(30*time.Second))
	m, _, err := snapshot.Current()
	if err != nil {
		t.Fatal(err)
	}
	f := pair[0]
	if !matchesReviewFixture(m, f, testPublisher, testPlacement, testDSP) {
		t.Fatal("signed fixture mismatch")
	}
	// Keep the real auction and change only one owner at a time.
	foreign := f
	foreign.Tenant = [16]byte{15: 85}
	if matchesReviewFixture(m, foreign, testPublisher, testPlacement, testDSP) {
		t.Fatal("ticket tenant")
	}
	foreign = f
	foreign.Advertiser = [16]byte{22}
	if matchesReviewFixture(m, foreign, testPublisher, testPlacement, testDSP) {
		t.Fatal("ticket reviewer organization")
	}
	foreign = f
	foreign.Property[0] ^= 1
	if matchesReviewFixture(m, foreign, testPublisher, testPlacement, testDSP) {
		t.Fatal("foreign property")
	}
	for _, ids := range [][3]string{
		{strings.Repeat("03", 16), testPlacement, testDSP},
		{testPublisher, strings.Repeat("02", 16), testDSP},
		{testPublisher, testPlacement, strings.Repeat("04", 16)},
	} {
		if matchesReviewFixture(m, f, ids[0], ids[1], ids[2]) {
			t.Fatal("ticket fixture scope")
		}
	}
}

// Fixture compatibility only. The manifest has no IAM or winning-bid authority.
func matchesReviewFixture(m *snapshot.Manifest, f identity.BrandFrame, publisher, placement, dsp string) bool {
	site := hex.EncodeToString(f.Property[:])
	property := m.Properties[site]
	return hex.EncodeToString(f.Tenant[:]) == testTenant && f.Advertiser == ([16]byte{3}) &&
		site == m.SupplyEndpoints[testSupply].PropertyID && property.ID == site &&
		publisher != "" && property.PublisherID == publisher && m.Publishers[publisher].ID == publisher &&
		placement == testPlacement && m.Placements[placement].PropertyID == site &&
		dsp == testDSP && m.DSPEndpoints[dsp].ID == dsp
}
