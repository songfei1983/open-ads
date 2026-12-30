//go:build draftlive && inventorylive

package control

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

func (c deliveryCase) openMedia(t *testing.T, p *workerProbe) *mediaFlow {
	return c.openMediaOn(t, p, p.supply)
}
func (c deliveryCase) openMediaOn(t *testing.T, p *workerProbe, writer *sql.DB) *mediaFlow {
	t.Helper()
	ctx := t.Context()
	plan := c.d.plan
	m, err := c.d.Snapshot(ctx, c.media, c.actor, plan)
	if err != nil {
		t.Fatal(err)
	}
	tenant := deliveryID(plan.Tenant)
	cache := &valkey.Client{Address: os.Getenv("DELIVERY_ADDR"), Password: os.Getenv("RBAC_LIVE_PASSWORD"), Timeout: time.Second}
	if !strings.HasPrefix(cache.Address, "127.0.0.1:") || cache.Password == "" {
		t.Fatal("private budget cache required")
	}
	t.Cleanup(func() {
		if err := cache.Close(); err != nil {
			t.Error(err)
		}
	})
	bidder := httptest.NewUnstartedServer(nil)
	t.Cleanup(bidder.Close)
	secret := rand.Text() + rand.Text()
	origin := "http://" + bidder.Listener.Addr().String()
	bidder.Config.Handler, err = c.d.BidLoss(ctx, c.media, c.actor, origin, secret, cache)
	if err != nil {
		t.Fatal(err)
	}
	flow := &mediaFlow{origin: origin, secret: secret, seat: deliveryID(plan.Seat), cache: cache, incoming: make(chan string, 1), resume: make(chan struct{}), done: make(chan struct{}, 1)}
	bidder.Config.Handler = flow.observe(bidder.Config.Handler)
	bidder.Start()
	asset := m.Creatives[deliveryID(plan.Asset)]
	a := asset.AssetMeta
	creative := synthetic.Creative{ID: asset.ID, AssetRef: a.AssetRef, AssetSHA256: a.Hash, Width: a.Width, Height: a.Height, MIMEType: a.MIMEType, LandingURLHost: a.Host, LandingURL: a.LandingURL, Status: "active", ReviewState: "approved", Version: 1}
	route := synthetic.Route{Win: plan.Win, Tenant: tenant, Publisher: deliveryID(plan.Publisher), Placement: deliveryID(plan.Placement), Seat: deliveryID(plan.Seat), Origin: origin, Secret: secret, Creative: creative, CPM: plan.CPM}
	supplyKey := rand.Text() + rand.Text()
	if err := synthetic.Provision(ctx, p.supply, cache.Address, cache.Password, supplyKey, route); err != nil {
		t.Fatal(err)
	}
	principal := rbac.Principal{Tenant: plan.Tenant, Actor: plan.Publisher, Membership: plan.Publisher, Organization: plan.Publisher, Kind: "publisher", Epoch: plan.Epoch}
	sessions := map[string]rbac.Session{c.media: {Subject: principal, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: plan.Publisher}}}}
	if plan.Win {
		flow.inventory = c.publishSlot(t, p, sessions)
		if err := synthetic.Flush(ctx, p.supply, tenant, cache.Address, cache.Password); err != nil {
			t.Fatal(err)
		}
	}
	if c.observe != nil {
		c.observe(&route)
	}
	h, err := synthetic.Supply(p.iam, writer, p.demand, sessions, route)
	if err != nil {
		t.Fatal(err)
	}
	flow.mount(t, h, supplyKey, route, p)
	return flow
}

func requestMedia(t *testing.T, srv *httptest.Server, placement, token, key string, want int) {
	t.Helper()
	body := `{"id":"same","imp":[{"id":"1","tagid":"` + placement + `","banner":{"w":8,"h":2}}],"site":{"domain":"example.test"}}`
	req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/openrtb2/auction", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Supply-Key", key)
	if err := requestauth.SignRequest(req, []byte(body), []byte(key), time.Now()); err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(resp.Body)
	var v struct {
		NBR  int
		Code string
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil || resp.StatusCode != want || want == 200 && v.NBR != 2 {
		t.Fatalf("media got %d want %d code=%s err=%v", resp.StatusCode, want, v.Code, err)
	}
}

type mediaFlow struct {
	winner               string
	inventory            func(string, string, string, int)
	drain                func() (int, error)
	server               *httptest.Server
	key                  string
	send                 func(*testing.T, string, int)
	origin, secret, seat string
	cache                *valkey.Client
	incoming             chan string
	resume               chan struct{}
	done                 chan struct{}
}

func (f *mediaFlow) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Notice-ID") != "" && r.Method == "GET" {
			select {
			case f.incoming <- r.URL.RequestURI():
				select {
				case <-f.resume:
				case <-r.Context().Done():
					return
				}
				defer func() {
					select {
					case f.done <- struct{}{}:
					default:
					}
				}()
			default:
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (f *mediaFlow) callback(t *testing.T, path, key string, want int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", f.origin+path, nil)
	if err != nil {
		t.Fatal("invalid loss URL")
	}
	req.Header.Set(requestauth.HeaderSeatID, f.seat)
	if err := requestauth.SignRequest(req, nil, []byte(key), time.Now()); err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal("loss transport")
	}
	defer closeResource(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("callback HTTP %d want %d", resp.StatusCode, want)
	}
}

func (f *mediaFlow) checkBudget(t *testing.T, p *workerProbe, plan DeliveryPlan, held string, want int) {
	t.Helper()
	f.budget(t, p, plan, held, want, "loss", 0)
}

func (f *mediaFlow) budget(t *testing.T, p *workerProbe, plan DeliveryPlan, held string, want int, outcome string, amount int64) {
	t.Helper()
	ctx := t.Context()
	rows, err := p.demand.QueryContext(ctx, `SELECT lower(hex(l.lease_id)),b.spent_micros FROM budget_lease l JOIN budget_account b ON b.tenant_id=l.tenant_id AND b.line_item_id=l.line_item_id AND b.budget_scope=l.budget_scope AND b.period_start=l.period_start WHERE l.tenant_id=? AND l.line_item_id=?`, plan.Tenant[:], plan.Line[:])
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Error(err)
		}
	}()
	n := 0
	for rows.Next() {
		var id string
		var spent int64
		if err := rows.Scan(&id, &spent); err != nil || spent != amount {
			t.Fatal("unexpected spend", err)
		}
		key := "dsp:budget:runtime:{" + deliveryID(plan.Tenant) + "}:" + id
		v, err := f.cache.Do(ctx, "HGET", key, "held_micros")
		if err != nil || v != held {
			t.Fatalf("held=%v expected=%s err=%v", v, held, err)
		}
		n++
	}
	if rows.Err() != nil || n != 2 {
		t.Fatal("missing budget scopes")
	}
	var receipts int
	err = p.demand.QueryRowContext(ctx, `SELECT COUNT(*) FROM budget_reservation_settlement s JOIN budget_lease l ON l.tenant_id=s.tenant_id AND l.lease_id=s.lease_id JOIN synthetic_delivery d ON d.tenant_id=l.tenant_id AND d.line_id=l.line_item_id
WHERE d.tenant_id=? AND d.publisher_id=? AND d.advertiser_id=? AND d.seat_id=? AND s.outcome=? AND s.actual_amount_micros=? AND s.reserved_max_micros=60`, plan.Tenant[:], plan.Publisher[:], plan.Advertiser[:], plan.Seat[:], outcome, amount).Scan(&receipts)
	if err != nil || receipts != want {
		t.Fatalf("settlement receipts=%d want=%d err=%v", receipts, want, err)
	}
}

func mediaJourney(t *testing.T, p *workerProbe, pair [2]deliveryCase) func(*testing.T) {
	t.Helper()
	servers := []*mediaFlow{pair[0].openMedia(t, p), pair[1].openMedia(t, p)}
	foreign := pair[1].otherSeat(t, servers[1].cache)
	var paths [2]string
	t.Run("delivery", func(t *testing.T) {
		for i, c := range pair {
			t.Run([]string{"A", "B"}[i], func(t *testing.T) {
				t.Parallel()
				f, other := servers[i], servers[1-i]
				f.send(t, pair[1-i].media, 401)
				f.send(t, c.media, 200)
				select {
				case paths[i] = <-f.incoming:
				case <-time.After(2 * time.Second):
					t.Fatal("missing SSP loss")
				}
				path := paths[i]
				if !strings.Contains(path, "reason=100&ref=") {
					t.Fatal("expected below-floor loss")
				}
				other.callback(t, path, other.secret, 403)
				if i == 1 {
					foreign.callback(t, path, foreign.secret, 403)
					foreignSeat := *f
					foreignSeat.seat = foreign.seat
					foreignSeat.callback(t, path, foreign.secret, 403)
				}
				f.callback(t, path, other.secret, 403)
				f.checkBudget(t, p, c.d.plan, "60", 0)
				close(f.resume)
				select {
				case <-f.done:
				case <-time.After(2 * time.Second):
					t.Fatal("missing loss completion")
				}
				f.checkBudget(t, p, c.d.plan, "0", 2)
				f.callback(t, path, f.secret, 200)
				f.checkBudget(t, p, c.d.plan, "0", 2)
			})
		}
	})
	return func(t *testing.T) {
		t.Helper()
		servers[1].callback(t, paths[1], servers[1].secret, 403)
		servers[1].checkBudget(t, p, pair[1].d.plan, "0", 2)
	}
}

// A different publisher in B receives its own approved seat, campaign,
// line, budget and signing key. Its valid signature must not release B's hold.
func (c deliveryCase) otherSeat(t *testing.T, cache *valkey.Client) *mediaFlow {
	t.Helper()
	ctx := t.Context()
	p := c.d.plan
	p.Publisher, p.Seat, p.Campaign, p.Line, p.Placement = rbac.ID{39}, rbac.ID{40}, rbac.ID{41}, rbac.ID{42}, rbac.ID{43}
	d, err := NewSyntheticDelivery(c.d.w, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Approve(ctx, c.other, c.actor, c.review, p); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	t.Cleanup(srv.Close)
	f := &mediaFlow{origin: "http://" + srv.Listener.Addr().String(), secret: rand.Text() + rand.Text(), seat: deliveryID(p.Seat), cache: cache}
	srv.Config.Handler, err = d.BidLoss(ctx, c.other, c.actor, f.origin, f.secret, cache)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start()
	return f
}

func (flow *mediaFlow) mount(t *testing.T, h http.Handler, supplyKey string, route synthetic.Route, p *workerProbe) {
	t.Helper()
	ctx := t.Context()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	flow.server, flow.key = server, supplyKey
	if route.Win {
		close(flow.resume)
	}
	flow.drain = func() (int, error) { return route.Drain(ctx, p.supply) }
	flow.send = func(t *testing.T, token string, want int) {
		t.Helper()
		requestMedia(t, server, route.Placement, token, supplyKey, want)
	}
}
