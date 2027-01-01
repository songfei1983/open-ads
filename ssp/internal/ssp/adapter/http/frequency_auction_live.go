//go:build frequencylive && frequencybridge && consentlive && budgetpair

package http

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

// FrequencyAuction is a single opportunity supplied entirely by trusted assembly.
// The opaque DSP reference must verify against the prepared reservation.
type FrequencyAuction struct {
	Tenant, Auction, Imp, Bid, Seat string
	Opportunity                     [16]byte
	Hold                            [32]byte
	Generation, Policy              uint64
	Earliest, Deadline              time.Time
	Verify                          func(string) bool
}

func (p FrequencyAuction) request() auction.Request {
	r := auction.Request{AuctionID: p.Auction, PlacementID: "slot", Width: 300, Height: 250, Currency: "USD", TMax: 3 * time.Second}
	r.PinImpression(p.Imp, p.Seat)
	return r
}

func (p FrequencyAuction) SourceKey() [32]byte {
	return ledger.SourceEventKey(p.Tenant, p.Auction, p.Bid, p.Imp, ledger.EventTypeImpression, 1)
}

func (p FrequencyAuction) Wire() ([]byte, error) { return p.request().FrequencyWire() }

func (p FrequencyAuction) inventory(origin, key string) *snapshot.Manifest {
	const active = snapshot.StatusActive
	creative := snapshot.Creative{ID: "banner", Status: active, ReviewState: snapshot.ReviewStateApproved, Width: 300, Height: 250, MIMEType: "image/png", AssetRef: "synthetic", AssetSHA256: "synthetic"}
	return &snapshot.Manifest{
		Publishers:      map[string]snapshot.Publisher{"pub": {ID: "pub", Status: active}},
		Properties:      map[string]snapshot.Property{"site": {ID: "site", PublisherID: "pub", Status: active}},
		AuctionPolicies: map[string]snapshot.AuctionPolicy{"policy": {ID: "policy", Status: active}},
		Placements:      map[string]snapshot.Placement{"slot": {ID: "slot", PropertyID: "site", AuctionPolicyID: "policy", Status: active, Width: 300, Height: 250, Currency: "USD"}},
		DSPEndpoints:    map[string]snapshot.DSPEndpoint{p.Seat: {ID: p.Seat, Status: active, SigningSecret: key, BidURL: origin + "/openrtb2/bid", CallbackHosts: []string{"127.0.0.1"}, CreativeWhitelist: map[string]snapshot.Creative{"banner": creative}}},
	}
}

func localBidder(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && origin == "http://"+u.Host
}

// Handler is an isolated trigger. No SDK, callback dispatcher or legacy tracking route.
func (p FrequencyAuction) Handler(db *sql.DB, origin, key string) (http.Handler, error) {
	if !localBidder(origin) || db == nil || key == "" || p.Verify == nil || p.Imp == "" || p.Seat == "" {
		return nil, errors.New("invalid synthetic endpoint")
	}
	store, err := ledger.NewStore(db, p.Tenant)
	if err != nil {
		return nil, err
	}
	var secret [32]byte
	rand.Read(secret[:])
	codec, err := token.NewCodec(secret[:], 1)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: &config.Config{AdminTenantID: p.Tenant, RenderTokenTTL: 30 * time.Second, EventTokenTTL: 30 * time.Second}, codec: codec, tracker: &render.Tracker{Codec: codec, TenantID: p.Tenant, Store: store}}
	engine := auction.NewEngine(nil, nil, auction.AllowPrivateTargets())
	m := p.inventory(origin, key)
	var used atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auction", func(w http.ResponseWriter, r *http.Request) {
		if !used.CompareAndSwap(false, true) {
			w.WriteHeader(409)
			return
		}
		o := engine.Run(r.Context(), m, p.request())
		if !o.Filled {
			w.WriteHeader(204)
			return
		}
		ad, err := p.mint(r, s, m, o)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if _, err := w.Write([]byte(ad.EventToken)); err != nil {
			return
		}
	})
	return mux, nil
}

func (p FrequencyAuction) mint(r *http.Request, s *Server, m *snapshot.Manifest, o auction.Outcome) (adTokens, error) {
	ref := o.Winner.Reservation
	if !p.Verify(ref) {
		return adTokens{}, errors.New("unverified reservation")
	}
	expected := token.EventClaims{TenantID: p.Tenant, PublisherID: "pub", PropertyID: "site", PlacementID: "slot", AuctionID: p.Auction, ImpID: p.Imp, BidID: p.Bid, DSPEndpointID: p.Seat, CreativeID: "banner", Reservation: ref, BidCPMMicros: 7000, BillableMicros: 7, Currency: "USD", BURLTarget: "http://127.0.0.1:8081/rtb/v1/billable/" + p.Bid}
	s.pinFrequencyMint(render.FrequencyScope{Expected: expected, Opportunity: p.Opportunity, Hold: p.Hold, Generation: p.Generation, Policy: p.Policy, LatestIssue: p.Earliest.Add(10 * time.Second), Upper: p.Deadline})
	// Never expose an event token before its held interval begins.
	select {
	case <-r.Context().Done():
		return adTokens{}, r.Context().Err()
	case <-time.After(time.Until(p.Earliest)):
	}
	return s.mintAd(r, m, m.Placements["slot"], o)
}
