package http

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

func TestMintRegistrationFailureDoesNotReportLoss(t *testing.T) {
	codec, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: &config.Config{EventTokenTTL: time.Minute, RenderTokenTTL: time.Minute}, codec: codec}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "https://ssp.example/auction", nil)
	var notices [1]auction.Notice
	out := auction.Outcome{Filled: true, Notices: notices[:0], Winner: auction.Bid{CPMMicros: 60000, LURL: "https://invalid.example/loss"}}
	mint := func() (adTokens, error) {
		return s.finalizeAuction(req, &snapshot.Manifest{}, snapshot.Placement{}, out)
	}
	if ad, e := mint(); e != nil || ad.EventToken == "" || !strings.HasPrefix(ad.RenderURL, "https://ssp.example/render/v1/") {
		t.Fatal("default mint", e)
	}
	unknown := errors.New("unknown registration")
	s.registerMint = func(context.Context, token.EventClaims, string) error { return unknown }
	if ad, e := mint(); !errors.Is(e, unknown) || ad != (adTokens{}) || notices[0].URL != "" {
		t.Fatal("uncertain mint leaked tokens or produced a loss", e)
	}
}
