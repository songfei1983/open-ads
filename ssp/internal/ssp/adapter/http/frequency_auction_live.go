//go:build frequencylive && frequencybridge && consentlive && budgetpair

package http

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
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
	// PublishedPNG pins the independently approved synthetic upload before bidding.
	PublishedPNG                    [32]byte
	Tenant, Auction, Imp, Bid, Seat string
	Opportunity                     [16]byte
	Hold                            [32]byte
	Generation, Policy              uint64
	Earliest, Deadline              time.Time
	Verify                          func(string) bool
}

const (
	publisherID       = "018f7a3b2c9d7e1fa3b4c5d6e7f89001"
	propertyID        = "018f7a3b2c9d7e1fa3b4c5d6e7f89002"
	placementID       = "018f7a3b2c9d7e1fa3b4c5d6e7f89005"
	bannerID          = "018f7a3b2c9d7e1fa3b4c5d6e7f89008"
	frequencyEndpoint = "02000000000000000000000000000000"
)

func (p FrequencyAuction) request() auction.Request {
	r := auction.Request{AuctionID: p.Auction, PlacementID: placementID, Width: 300, Height: 250, Currency: "USD", TMax: 3 * time.Second}
	r.PinImpression(p.Imp, p.Seat)
	return r
}

func (p FrequencyAuction) SourceKey() [32]byte {
	return ledger.SourceEventKey(p.Tenant, p.Auction, p.Bid, p.Imp, ledger.EventTypeImpression, 1)
}

func (p FrequencyAuction) Wire() ([]byte, error) { return p.request().FrequencyWire() }

func (p FrequencyAuction) inventory(origin, key string) *snapshot.Manifest {
	const active = snapshot.StatusActive
	creative := snapshot.Creative{ID: bannerID, Status: active, ReviewState: snapshot.ReviewStateApproved, Width: 300, Height: 250, MIMEType: "image/png", AssetRef: "synthetic", AssetSHA256: "synthetic"}
	if p.PublishedPNG != ([32]byte{}) {
		creative.AssetSHA256 = hex.EncodeToString(p.PublishedPNG[:])
		creative.AssetRef = "as:" + p.Tenant + ":" + creative.AssetSHA256
		creative.LandingURLHost = "ads.example.test"
		creative.LandingURL = "https://ads.example.test/landing"
	}
	return &snapshot.Manifest{
		Publishers:      map[string]snapshot.Publisher{publisherID: {ID: publisherID, Status: active}},
		Properties:      map[string]snapshot.Property{propertyID: {ID: propertyID, PublisherID: publisherID, Status: active}},
		AuctionPolicies: map[string]snapshot.AuctionPolicy{"policy": {ID: "policy", Status: active}},
		Placements:      map[string]snapshot.Placement{placementID: {ID: placementID, PropertyID: propertyID, AuctionPolicyID: "policy", Status: active, Width: 300, Height: 250, Currency: "USD"}},
		DSPEndpoints:    map[string]snapshot.DSPEndpoint{frequencyEndpoint: {ID: frequencyEndpoint, Status: active, SigningSecret: key, BidURL: origin + "/openrtb2/bid", CallbackHosts: []string{"127.0.0.1"}, CreativeWhitelist: map[string]snapshot.Creative{bannerID: creative}}},
	}
}

func localBidder(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" && origin == "http://"+u.Host
}

// Handler is an isolated trigger. No callback dispatcher or legacy tracking route.
func (p FrequencyAuction) Handler(db *sql.DB, origin, key string) (*FrequencySession, error) {
	if !localBidder(origin) || db == nil || key == "" || p.Verify == nil || p.Imp == "" || p.Seat != "dsp-"+frequencyEndpoint {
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
	s := &Server{cfg: &config.Config{AdminTenantID: p.Tenant, RenderTokenTTL: 18 * time.Second, EventTokenTTL: 18 * time.Second}, codec: codec, tracker: &render.Tracker{Codec: codec, TenantID: p.Tenant, Store: store}}
	engine := auction.NewEngine(nil, nil, auction.AllowPrivateTargets())
	m := p.inventory(origin, key)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	session := &FrequencySession{tracker: s.tracker, key: private}
	var used atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sdk/v1/impressions", session.impression)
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
		ad, err := p.mint(r, s, m, o, session)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if _, err := w.Write([]byte(ad.EventToken)); err != nil {
			return
		}
	})
	session.Handler = mux
	return session, nil
}

func (p FrequencyAuction) mint(r *http.Request, s *Server, m *snapshot.Manifest, o auction.Outcome, session *FrequencySession) (adTokens, error) {
	ref := o.Winner.Reservation
	if !p.Verify(ref) {
		return adTokens{}, errors.New("unverified reservation")
	}
	expected := token.EventClaims{TenantID: p.Tenant, PublisherID: publisherID, PropertyID: propertyID, PlacementID: placementID, AuctionID: p.Auction, ImpID: p.Imp, BidID: p.Bid, DSPEndpointID: frequencyEndpoint, CreativeID: bannerID, Reservation: ref, BidCPMMicros: 7000, BillableMicros: 7, Currency: "USD", BURLTarget: "http://127.0.0.1:8081/rtb/v1/billable/" + p.Bid}
	scope := s.pinFrequencyMint(render.FrequencyScope{Expected: expected, Opportunity: p.Opportunity, Hold: p.Hold, Generation: p.Generation, Policy: p.Policy, LatestIssue: p.Earliest, Upper: p.Deadline})
	ad, err := s.mintAd(r, m, m.Placements[placementID], o)
	if err != nil {
		return adTokens{}, err
	}
	// Never expose an event token before its held interval begins.
	select {
	case <-r.Context().Done():
		return adTokens{}, r.Context().Err()
	case <-time.After(time.Until(p.Earliest)):
	}
	if scope.Expected.Expired(time.Now()) || r.Context().Err() != nil {
		return adTokens{}, errors.New("missed visibility window")
	}
	session.registered.Store(scope)
	return ad, nil
}
