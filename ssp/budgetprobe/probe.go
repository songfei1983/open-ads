//go:build budgetprobe

// Package budgetprobe drives the SSP auction against a single isolated loopback DSP.
package budgetprobe

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

type pinnedSeat struct {
	host   string
	base   http.RoundTripper
	status atomic.Int32
}

func (p *pinnedSeat) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "http" || r.URL.Host != p.host || r.Host != p.host || r.URL.User != nil {
		return nil, errors.New("off-origin probe request")
	}
	allowed := r.Method == "POST" && r.URL.Path == "/openrtb2/bid" || r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/rtb/v1/loss/")
	if !allowed {
		return nil, errors.New("unexpected probe route")
	}
	req := r.Clone(r.Context())
	req.Header.Set(requestauth.HeaderSeatID, "seat")
	resp, err := p.base.RoundTrip(req)
	if err == nil {
		p.status.Store(int32(resp.StatusCode))
	}
	return resp, err
}

const placementID = "018f7a3b2c9d7e1fa3b4c5d6e7f89005"
const hash = "bbbb000000000000000000000000000000000000000000000000000000000000"

func manifestFor(endpoint snapshot.DSPEndpoint) *snapshot.Manifest {
	return &snapshot.Manifest{
		Version: snapshot.FormatVersion(1),
		Publishers: map[string]snapshot.Publisher{
			"018f7a3b2c9d7e1fa3b4c5d6e7f89001": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89001", Status: snapshot.StatusActive},
		},
		Properties: map[string]snapshot.Property{
			"018f7a3b2c9d7e1fa3b4c5d6e7f89002": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89002", PublisherID: "018f7a3b2c9d7e1fa3b4c5d6e7f89001", Status: snapshot.StatusActive},
		},
		AuctionPolicies: map[string]snapshot.AuctionPolicy{
			"018f7a3b2c9d7e1fa3b4c5d6e7f89003": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89003", At: 1, TieBreaker: snapshot.TieBreakerPriorityThenHash,
				FloorEnforcement: snapshot.FloorEnforcementStrict, CurrencyPolicy: snapshot.CurrencyPolicyExactMatch, Status: snapshot.StatusActive},
		},
		Placements: map[string]snapshot.Placement{
			placementID: {ID: placementID, PropertyID: "018f7a3b2c9d7e1fa3b4c5d6e7f89002", AuctionPolicyID: "018f7a3b2c9d7e1fa3b4c5d6e7f89003",
				Width: 728, Height: 90, FloorCPMMicros: 1_000, Currency: "USD", Status: snapshot.StatusActive},
		},
		DSPEndpoints: map[string]snapshot.DSPEndpoint{endpoint.ID: endpoint},
	}
}

// ErrSeatDenied requires an actual HTTP authentication rejection.
var ErrSeatDenied = errors.New("seat denied")

// RunLoss retains a validated tentative winner only until the exchange rejects it.
// The returned function sends only the resulting loss through Engine.Notify.
func RunLoss(ctx context.Context, origin, tenant, key string) (func() int, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || origin != "http://"+u.Host || key == "" {
		return nil, errors.New("invalid probe endpoint")
	}
	e := auction.NewEngine(nil, nil, auction.AllowPrivateTargets())
	seat := &pinnedSeat{host: u.Host, base: e.Client.Transport}
	e.Client.Transport = seat
	e.NoticeClient = &http.Client{Transport: seat, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	creative := snapshot.Creative{ID: "cr-1", AssetRef: "as:" + tenant + ":" + hash, AssetSHA256: hash, Width: 728, Height: 90, MIMEType: "image/png", LandingURLHost: "example.com", LandingURL: "https://example.com/landing", Status: snapshot.StatusActive, ReviewState: snapshot.ReviewStateApproved, Version: 1}
	ep := snapshot.DSPEndpoint{ID: "seat", Name: "seat", BidURL: origin + "/openrtb2/bid", SigningSecret: key, OpenRTBProfile: "openrtb2.6", CallbackHosts: []string{"127.0.0.1"}, Priority: 1, TimeoutMS: 150, Status: snapshot.StatusActive, CreativeWhitelist: map[string]snapshot.Creative{creative.ID: creative}}
	out := e.Run(ctx, manifestFor(ep), auction.Request{AuctionID: "same", PlacementID: placementID, Width: 728, Height: 90, SiteDomain: "example.com", SitePage: "https://example.com/sports", Currency: "USD", FloorCPMMicros: 1000, TMax: 150 * time.Millisecond})
	if !out.Filled && seat.status.Load() == http.StatusUnauthorized {
		return nil, ErrSeatDenied
	}
	if !out.Filled || out.Winner.CPMMicros != 60000 {
		return nil, fmt.Errorf("SSP bid status=%d rejections=%v", seat.status.Load(), out.Rejections)
	}
	out.RejectWinner()
	if out.Filled || len(out.Notices) != 1 || out.Notices[0].Reason != auction.LossExchangeFilter {
		return nil, errors.New("expected exchange loss only")
	}
	return func() int { seat.status.Store(0); e.Notify(ctx, out); return int(seat.status.Load()) }, nil
}
