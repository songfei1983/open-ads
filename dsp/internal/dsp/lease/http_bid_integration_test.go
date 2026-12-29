//go:build budgetprobe

package lease_test

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	dsphttp "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/budgetprobe"
)

type bidProbe struct {
	tenant, line, key string
	codec             *lease.TokenCodec
	store             *lease.SQLBudgetStore
	holds             *lease.ValkeyReserver
	grants            []lease.LeaseGrant
}

func (p bidProbe) serve(t *testing.T) *httptest.Server {
	t.Helper()
	s := dsphttp.NewServer(&config.Config{AdminTenantID: p.tenant, BidTimeout: 25 * time.Millisecond, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "seat", APIKey: p.key}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d := decision.NewFixtureDecisioner(p.tenant)
	d.TenantID = p.tenant
	d.Reserver = p.holds
	d.TokenCodec = p.codec
	srv := httptest.NewUnstartedServer(nil)
	d.BaseNoticeURL = "http://" + srv.Listener.Addr().String()
	s.SetDecisioner(d)
	s.SetTokenCodec(p.codec)
	s.SetSettlementStore(p.store)
	s.SetReserver(p.holds)
	s.SetReady(true)
	srv.Config.Handler = s.SyntheticBidLoss(p.line)
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func signedProbe(t *testing.T, endpoint, key, body string, want int) []byte {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r, err := http.NewRequestWithContext(t.Context(), method, endpoint, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal("request")
	}
	r.Header.Set(requestauth.HeaderSeatID, "seat")
	r.Header.Set("Content-Type", "application/json")
	if err := requestauth.SignRequest(r, []byte(body), []byte(key), time.Now()); err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal("transport")
	}
	defer closeTestResource(t, resp.Body)
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != want {
		t.Fatalf("status=%d want=%d err=%v", resp.StatusCode, want, err)
	}
	return data
}

func bidPath(t *testing.T, srv *httptest.Server, p bidProbe) string {
	t.Helper()
	const body = `{"id":"same","imp":[{"id":"1","banner":{"w":728,"h":90}}],"site":{"domain":"example.com","page":"https://example.com/sports"},"cur":["USD"]}`
	raw := signedProbe(t, srv.URL+"/openrtb2/bid", p.key, body, 200)
	var result struct {
		SeatBid []struct{ Bid []struct{ LURL string } }
		NBR     int
	}
	if err := json.Unmarshal(raw, &result); err != nil || len(result.SeatBid) != 1 || len(result.SeatBid[0].Bid) != 1 {
		t.Fatalf("missing bid nbr=%d err=%v", result.NBR, err)
	}
	u, err := url.Parse(strings.ReplaceAll(result.SeatBid[0].Bid[0].LURL, "${AUCTION_LOSS}", "102"))
	if err != nil || u.Query().Get("ref") == "" {
		t.Fatal("missing loss reference")
	}
	return u.RequestURI()
}
func probeManifest(t *testing.T, version, line, campaign string) {
	t.Helper()
	manifest := &snapshot.Manifest{
		Version: version,
		Campaigns: map[string]domain.Campaign{
			campaign: {ID: campaign, Active: true, LineItemIDs: []string{line}},
		},
		LineItems: map[string]domain.LineItem{
			line: {
				ID: line, CampaignID: campaign, Active: true,
				CreativeIDs: []string{"cr-1"}, SiteDomain: "example.com",
				SitePage: "https://example.com/sports", BannerWidth: 728, BannerHeight: 90,
				BidCPMMicros: 60_000, Currency: "USD",
			},
		},
		Creatives: map[string]domain.Creative{
			"cr-1": {
				ID: "cr-1", Active: true,
				AssetMeta: domain.AssetMeta{MIMEType: "image/png", SizeKB: 50, Hash: "bbbb000000000000000000000000000000000000000000000000000000000000", Host: "example.com", AssetRef: "as:" + version + ":bbbb000000000000000000000000000000000000000000000000000000000000", Width: 728, Height: 90, LandingURL: "https://example.com/landing"},
			},
		},
	}
	if err := snapshot.Register(manifest); err != nil {
		t.Fatalf("register manifest: %v", err)
	}
}

func TestTenantHTTPBid(t *testing.T) { runTenantPair(t, exerciseLoss) }
func TestSSPTenantLoss(t *testing.T) { runTenantPair(t, exerciseSSP) }
func runTenantPair(t *testing.T, exercise func(*testing.T, *sql.DB, *valkey.Client, [2]bidProbe)) {
	t.Helper()
	addr := os.Getenv("PAUSED_ADDR")
	if !strings.HasPrefix(addr, "127.0.0.1:") || !strings.Contains(os.Getenv("DSP_MARIADB_TEST_DSN"), "@tcp(127.0.0.1:") {
		t.Fatal("isolated loopback resources required")
	}
	db := newIntegrationDB(t)
	ctx := t.Context()
	client := &valkey.Client{Address: addr, Password: os.Getenv("RBAC_LIVE_PASSWORD"), Timeout: time.Second}
	defer closeTestResource(t, client)
	advertiser, campaign, line := randomHex(t, 16), randomHex(t, 16), randomHex(t, 16)
	lineID := hex.EncodeToString(line)
	now := time.Now().UTC()

	codec, err := lease.NewTokenCodec("v1", randomHex(t, 32))
	if err != nil {
		t.Fatal(err)
	}
	var pair [2]bidProbe
	for i := range pair {
		tenant := randomHex(t, 16)
		seedLineItem(t, ctx, db, tenant, advertiser, campaign, line, "USD")
		id := hex.EncodeToString(tenant)

		store, err := lease.NewSQLBudgetStore(db, id)
		if err != nil {
			t.Fatal(err)
		}

		for _, scope := range []string{"daily", "lifetime"} {
			if err := store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); err != nil {
				t.Fatal(err)
			}
		}
		grants, err := store.AllocateRuntimeGrants(ctx, lineID, "owner", "request", 80, now)
		if err != nil {
			t.Fatal(err)
		}
		allocator, err := lease.NewValkeyBudgetAllocator(client, id, "owner")
		if err != nil {
			t.Fatal(err)
		}
		holds, err := lease.NewValkeyReserver(allocator, time.Minute, 11*time.Minute, time.Second, nil)
		if err != nil {
			t.Fatal(err)
		}

		for _, g := range grants {
			ok, err := store.ClaimRuntimeInstall(ctx, g.LeaseID)
			if err != nil || !ok {
				t.Fatal("install claim")
			}
		}
		if err := holds.InstallRuntimeGrants(ctx, grants, []bool{true, true}); err != nil {
			t.Fatal(err)
		}
		probeManifest(t, id, lineID, hex.EncodeToString(campaign))
		pair[i] = bidProbe{id, lineID, hex.EncodeToString(randomHex(t, 32)), codec, store, holds, grants}
	}
	exercise(t, db, client, pair)
}

func exerciseLoss(t *testing.T, db *sql.DB, client *valkey.Client, pair [2]bidProbe) {
	t.Helper()
	var marker int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM isolated_bid_probe").Scan(&marker); err != nil || marker != 0 {
		t.Fatal("disposable budget probe database required")
	}
	var paths [2]string
	for i, p := range pair {
		s := p.serve(t)
		paths[i] = bidPath(t, s, p)
		s.Close()
	}
	check := func(done int) {
		t.Helper()
		for i, p := range pair {
			want, n := "60", 0
			if i < done {
				want, n = "0", 2
			}
			checkBidHold(t, client, i, p.tenant, p.line, p.holds, p.grants, time.Now(), want)
			var count int
			if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=UNHEX(?)", p.tenant).Scan(&count); err != nil || count != n {
				t.Fatalf("tenant %d receipts=%d want=%d err=%v", i, count, n, err)
			}
		}
	}
	check(0)
	for i, p := range pair {
		s := p.serve(t)
		signedProbe(t, s.URL+paths[1-i], p.key, "", 403)
		signedProbe(t, s.URL+paths[i], pair[1-i].key, "", 403)
		signedProbe(t, s.URL+paths[i]+"&ref=extra", p.key, "", 403)
		other := p
		other.line = hex.EncodeToString(randomHex(t, 16))
		signedProbe(t, other.serve(t).URL+paths[i], p.key, "", 403)
		check(i)
		if _, err := db.ExecContext(t.Context(), "CREATE TRIGGER probe_loss_fault BEFORE INSERT ON budget_reservation_settlement FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='probe loss fault'"); err != nil {
			t.Fatal(err)
		}
		signedProbe(t, s.URL+paths[i], p.key, "", 500)
		check(i)
		if _, err := db.ExecContext(t.Context(), "DROP TRIGGER probe_loss_fault"); err != nil {
			t.Fatal(err)
		}
		signedProbe(t, s.URL+paths[i], p.key, "", 200)
		check(i + 1)
		s.Close()
		fresh, err := lease.NewSQLBudgetStore(db, p.tenant)
		if err != nil {
			t.Fatal(err)
		}
		p.store = fresh
		signedProbe(t, p.serve(t).URL+paths[i], p.key, "", 200)
		check(i + 1)
	}
}

func exerciseSSP(t *testing.T, db *sql.DB, client *valkey.Client, pair [2]bidProbe) {
	t.Helper()
	notify := concurrentBids(t, pair)
	for done := 0; done <= 2; done++ {
		for i, p := range pair {
			held, n := "60", 0
			if i < done {
				held, n = "0", 2
			}
			checkBidHold(t, client, i, p.tenant, p.line, p.holds, p.grants, time.Now(), held)
			var count, spent int
			err := db.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=UNHEX(?)), SUM(spent_micros) FROM budget_account WHERE tenant_id=UNHEX(?)", p.tenant, p.tenant).Scan(&count, &spent)
			if err != nil || count != n || spent != 0 {
				t.Fatalf("tenant %d receipts=%d spend=%d err=%v", i, count, spent, err)
			}
		}
		if done < 2 {
			for range 2 {
				if status := notify[done](); status != 200 {
					t.Fatalf("loss HTTP %d", status)
				}
			}
		}
	}
}

func concurrentBids(t *testing.T, pair [2]bidProbe) [2]func() int {
	t.Helper()
	var notify [2]func() int
	var failures [2]error
	var wg sync.WaitGroup
	start := make(chan struct{})
	servers := [2]*httptest.Server{pair[0].serve(t), pair[1].serve(t)}
	for i, p := range pair {
		srv := servers[i]
		if _, err := budgetprobe.RunLoss(t.Context(), srv.URL, p.tenant, pair[1-i].key); !errors.Is(err, budgetprobe.ErrSeatDenied) {
			t.Fatalf("expected HTTP 401, got %v", err)
		}
	}
	for i, p := range pair {
		srv := servers[i]
		wg.Go(func() {
			<-start
			notify[i], failures[i] = budgetprobe.RunLoss(t.Context(), srv.URL, p.tenant, p.key)
		})
	}
	close(start)
	wg.Wait()
	for _, err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	return notify
}
