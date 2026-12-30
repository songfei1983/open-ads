//go:build inventorylive

package http

import (
	"context"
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
	"github.com/songfei1983/open-ads/identity/schain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

// LossRoute comes from a separately approved tenant-specific delivery plan.
// Never accept a bidder URL, creative, or secret from the incoming media request.
type LossRoute struct {
	Observe                                            func(string, schain.Report)
	Win                                                bool
	Tenant, Publisher, Placement, Seat, Origin, Secret string
	Creative                                           snapshot.Creative
	CPM                                                int64
}

type localSeat struct {
	win, billing bool
	host, seat   string
	base         http.RoundTripper
}

func (l localSeat) allows(req *http.Request) bool {
	u := req.URL
	bid := req.Method == "POST" && u.Path == "/openrtb2/bid"
	loss := req.Method == "GET" && strings.HasPrefix(u.Path, "/rtb/v1/loss/")
	notice := l.win && req.Method == "GET" && strings.HasPrefix(u.Path, "/rtb/v1/win/")
	allowed := bid || loss || notice
	if l.billing {
		allowed = l.win && req.Method == "POST" && strings.HasPrefix(u.Path, "/rtb/v1/billable/") && u.RawQuery == ""
	}
	return allowed
}

func (l localSeat) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	if u.Host != l.host || req.Host != l.host || u.Scheme != "http" || u.User != nil || !l.allows(req) {
		return nil, errors.New("unapproved destination")
	}
	r := req.Clone(req.Context())
	r.Header.Set(requestauth.HeaderSeatID, l.seat)
	if l.win && !l.billing && r.URL.Path == "/openrtb2/bid" {
		if obs, ok := req.Context().Value(observationKey{}).(*supplyObservation); ok && obs.emit != nil {
			obs.emit(r.Header.Get("X-Request-ID"))
		}
	}
	return l.base.RoundTrip(r)
}

func localClient(route LossRoute, billing bool) (*http.Client, error) {
	u, err := url.Parse(route.Origin)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || route.Origin != "http://"+u.Host || len(route.Secret) < 32 || route.Seat == "" || route.CPM <= 0 {
		return nil, errors.New("invalid local route")
	}
	client := &http.Client{Transport: localSeat{route.Win, billing, u.Host, route.Seat, &http.Transport{DisableKeepAlives: true}}, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return client, nil
}

func (route LossRoute) Drain(ctx context.Context, db *sql.DB) (int, error) {
	if !route.Win {
		return 0, errors.New("no winning plan")
	}
	client, err := localClient(route, true)
	if err != nil {
		return 0, err
	}
	store, err := ledger.NewStore(db, route.Tenant)
	if err != nil {
		return 0, err
	}
	sender := ledger.Sender{Store: ledger.RoutedOutbox{Store: store, Seat: route.Seat, Publisher: route.Publisher, Placement: route.Placement, Creative: route.Creative.ID}, Client: client, SigningSecret: []byte(route.Secret)}
	return sender.Drain(ctx)
}

func (s *Server) PinLoss(route LossRoute) error {
	client, err := localClient(route, false)
	if err != nil {
		return err
	}
	if route.Observe != nil {
		s.project = func(body []byte, _ string, req *supplyRequest) int {
			report, err := schain.Read(body)
			if err == nil && req.Imp[0].ID == "1" && req.Imp[0].Video == nil {
				req.lookup = func(ctx context.Context) {
					if obs, ok := ctx.Value(observationKey{}).(*supplyObservation); ok {
						obs.emit = func(id string) { route.Observe(id, report) }
					}
				}
			}
			return 0
		}
	}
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
