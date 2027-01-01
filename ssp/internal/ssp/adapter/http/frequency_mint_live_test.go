//go:build frequencylive

package http

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

func mintDB(t *testing.T) *sql.DB {
	dsn := os.Getenv("SSP_MARIADB_TEST_DSN")
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.DBName != "frequency_supply" {
		t.Fatal("isolated DB required")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestFrequencyMint(t *testing.T) {
	db := mintDB(t)
	for _, mode := range []string{"registered", "lost", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			checkMint(t, db, mode)
		})
	}
}

func checkMint(t *testing.T, db *sql.DB, mode string) {
	id, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	newServer, plan := mintFactory(t, db, id, now)
	s := newServer()
	o := auction.Outcome{Filled: true, AuctionID: "auction", Winner: auction.Bid{BidID: "bid", ImpID: "imp", EndpointID: "seat", CreativeID: "creative", Reservation: "receipt", CPMMicros: 60000, Currency: "USD"}}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/auction", nil)
	mint := func(x auction.Outcome, want bool) adTokens { return assertMint(t, s, req, x, want) }
	rejectOtherWinners(o, mint)
	if mode == "lost" {
		orig := s.registerMint
		s.registerMint = func(ctx context.Context, c token.EventClaims, v string) error {
			if err := orig(ctx, c, v); err != nil {
				return err
			}
			return errors.New("lost confirmation")
		}
	}
	if mode == "cancelled" {
		ctx, cancel := context.WithCancel(req.Context())
		cancel()
		req = req.WithContext(ctx)
	}
	ad := mint(o, mode == "registered")
	req = httptest.NewRequestWithContext(t.Context(), "POST", "/auction", nil)
	mint(o, false)
	checkGate(t, db, mode, plan, ad, s.codec)
	if mode != "cancelled" {
		newServer, _ = mintFactory(t, mintDB(t), id, now)
		s = newServer()
		mint(o, false)
	}
}

func mintFactory(t *testing.T, db *sql.DB, id string, now time.Time) (func() *Server, render.FrequencyScope) {
	store, err := ledger.NewStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	codec, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	plan := render.FrequencyScope{Expected: token.EventClaims{TenantID: id, PublisherID: "pub", PropertyID: "site", PlacementID: "slot", AuctionID: "auction", BidID: "bid", ImpID: "imp", CreativeID: "creative", DSPEndpointID: "seat", Reservation: "receipt", BidCPMMicros: 60000, BillableMicros: 60, Currency: "USD"}, Opportunity: [16]byte{3}, Hold: [32]byte{8}, Generation: 4, Policy: 7, LatestIssue: now.Add(time.Minute), Upper: now.Add(3 * time.Minute)}
	newServer := func() *Server {
		s := &Server{cfg: &config.Config{AdminTenantID: id, RenderTokenTTL: time.Minute, EventTokenTTL: 2 * time.Minute}, codec: codec, tracker: &render.Tracker{Codec: codec, TenantID: id, Store: store}}
		s.pinFrequencyMint(plan)
		return s
	}
	return newServer, plan
}

func assertMint(t *testing.T, s *Server, req *http.Request, x auction.Outcome, want bool) adTokens {
	t.Helper()
	// RejectWinner would append an exchange loss into this backing array.
	var notices [1]auction.Notice
	x.Notices = notices[:0]
	x.Winner.LURL = "https://invalid.example/loss"
	ad, e := s.finalizeAuction(req, &snapshot.Manifest{Properties: map[string]snapshot.Property{"site": {PublisherID: "pub"}}}, snapshot.Placement{ID: "slot", PropertyID: "site"}, x)
	if notices[0].URL != "" {
		t.Fatal("fabricated loss")
	}
	if want && (e != nil || ad.EventToken == "" || ad.RenderURL == "") || !want && (e == nil || ad != (adTokens{})) {
		t.Fatalf("want tokens=%v error=%v", want, e)
	}
	return ad
}

func rejectOtherWinners(o auction.Outcome, mint func(auction.Outcome, bool) adTokens) {
	for _, field := range []string{"bid", "imp", "auction", "reservation", "seat", "price", "creative"} {
		bad := o
		switch field {
		case "seat":
			bad.Winner.EndpointID = "other"
		case "price":
			bad.Winner.CPMMicros++
		case "creative":
			bad.Winner.CreativeID = "other"
		case "bid":
			bad.Winner.BidID = "other"
		case "imp":
			bad.Winner.ImpID = "other"
		case "auction":
			bad.AuctionID = "other"
		case "reservation":
			bad.Winner.Reservation = "other"
		}
		mint(bad, false)
	}
}

func checkGate(t *testing.T, db *sql.DB, mode string, plan render.FrequencyScope, ad adTokens, codec *token.Codec) {
	id := plan.Expected.TenantID
	var digest []byte
	var deadline int64
	err := db.QueryRowContext(t.Context(), "SELECT binding,deadline_ns FROM fc_gate WHERE tenant_id=UNHEX(?) AND opportunity=? AND hold_ref=? AND gen=4 AND policy_ver=7", strings.ReplaceAll(id, "-", ""), plan.Opportunity[:], plan.Hold[:]).Scan(&digest, &deadline)
	if mode == "cancelled" {
		if !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("unexpected registration", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if mode == "registered" {
		var c token.EventClaims
		if codec.Open(token.AudienceEvent, ad.EventToken, &c) != nil || c.ExpiresAt.UnixNano() != deadline || sha256.Sum256([]byte(ad.EventToken)) != [32]byte(digest) {
			t.Fatal("registration mismatch")
		}
	}
}
