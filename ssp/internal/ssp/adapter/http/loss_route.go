//go:build inventorylive

package http

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

// LossRoute comes from a separately approved tenant-specific delivery plan.
// Never accept a bidder URL, creative, or secret from the incoming media request.
type LossRoute struct {
	Win                                                bool
	Tenant, Publisher, Placement, Seat, Origin, Secret string
	Creative                                           snapshot.Creative
	CPM                                                int64
}

type localSeat struct {
	host, seat string
	base       http.RoundTripper
}

func (l localSeat) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	bid := req.Method == "POST" && u.Path == "/openrtb2/bid"
	loss := req.Method == "GET" && strings.HasPrefix(u.Path, "/rtb/v1/loss/")
	if u.Host != l.host || req.Host != l.host || u.Scheme != "http" || u.User != nil || (!bid && !loss) {
		return nil, errors.New("unapproved destination")
	}
	r := req.Clone(req.Context())
	r.Header.Set(requestauth.HeaderSeatID, l.seat)
	return l.base.RoundTrip(r)
}

func (s *Server) PinLoss(route LossRoute) error {
	u, err := url.Parse(route.Origin)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || route.Origin != "http://"+u.Host || len(route.Secret) < 32 || route.Seat == "" || route.CPM <= 0 {
		return errors.New("invalid local route")
	}
	client := &http.Client{Transport: localSeat{u.Host, route.Seat, &http.Transport{DisableKeepAlives: true}}, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s.engine.Client = client
	s.engine.NoticeClient = client
	s.cfg.AuctionTimeout = 250 * time.Millisecond
	return nil
}

func (r LossRoute) bind(m *snapshot.Manifest) bool {
	slot, ok := m.Supports(r.Placement)
	c := r.Creative
	if !ok || (slot.FloorCPMMicros <= r.CPM) != r.Win || slot.Width != c.Width || slot.Height != c.Height || c.ReviewState != snapshot.ReviewStateApproved || c.AssetRef != "as:"+r.Tenant+":"+c.AssetSHA256 {
		return false
	}
	m.Placements = map[string]snapshot.Placement{slot.ID: slot}
	m.DSPEndpoints = map[string]snapshot.DSPEndpoint{r.Seat: {ID: r.Seat, Name: "local", BidURL: r.Origin + "/openrtb2/bid", SigningSecret: r.Secret, OpenRTBProfile: "openrtb2.6", CallbackHosts: []string{"127.0.0.1"}, Priority: 1, TimeoutMS: 200, Status: snapshot.StatusActive, CreativeWhitelist: map[string]snapshot.Creative{c.ID: c}}}
	return true
}

func (s *Server) EnableSupplyEvents(db *sql.DB, tenant string) error {
	store, err := ledger.NewStore(db, tenant)
	if err != nil {
		return err
	}
	var key [32]byte
	rand.Read(key[:])
	codec, err := token.NewCodec(key[:], 1)
	if err != nil {
		return err
	}
	s.cfg.AdminTenantID = tenant
	s.cfg.RenderTokenTTL = time.Minute
	s.cfg.EventTokenTTL = time.Minute
	s.SetLedger(store)
	s.SetTokenCodec(codec)
	return nil
}
