//go:build frequencylive

package render_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

func frequencyDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("SSP_MARIADB_TEST_DSN")
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.DBName != "frequency_supply" {
		t.Fatal("requires isolated frequency_supply")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := db.Close(); e != nil {
			t.Error(e)
		}
	})
	return db
}

type sample struct {
	db      *sql.DB
	tracker render.Tracker
	scope   render.FrequencyScope
	sealed  string
}

func fixture(t *testing.T) *sample {
	t.Helper()
	f := unregistered(t)
	if err := f.tracker.RegisterFrequency(t.Context(), f.scope, f.sealed, func() time.Time { return f.scope.LatestIssue }); err != nil {
		t.Fatal(err)
	}
	return f
}

func unregistered(t *testing.T) *sample {
	t.Helper()
	db := frequencyDB(t)
	c := claims(t, time.Date(2026, 1, 2, 0, 1, 0, 0, time.UTC))
	id, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	c.TenantID = id
	s, err := ledger.NewStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	codec := newCodec(t)
	sealed, err := codec.Seal(token.AudienceEvent, c)
	if err != nil {
		t.Fatal(err)
	}
	return &sample{db, render.Tracker{Codec: codec, TenantID: id, Store: s}, render.FrequencyScope{Expected: c, TokenDigest: sha256.Sum256([]byte(sealed)), Opportunity: [16]byte{3}, Hold: [32]byte{8}, Generation: 4, Policy: 7, LatestIssue: c.ExpiresAt.Add(-2 * time.Minute), Upper: c.ExpiresAt}, sealed}
}

func (f *sample) send(t *testing.T, at time.Time, sealed, event string, want int) {
	t.Helper()
	calls := 0
	handler := f.tracker.FrequencyHandler(f.scope, func() time.Time { calls++; return at })
	ts := httptest.NewServer(handler)
	body, err := json.Marshal(map[string]string{"event_token": sealed, "event_id": event, "occurred_at": "2025-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "POST", ts.URL+"/sdk/v1/impressions", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	ts.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err = resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != want || calls > 1 || (want < 300 && calls != 1) {
		t.Fatalf("status=%d want=%d clock=%d", resp.StatusCode, want, calls)
	}
}

func (f *sample) counts(t *testing.T, want int) {
	t.Helper()
	for _, table := range []string{"ssp_delivery_event", "publisher_payable_ledger", "ssp_billable_outbox", "fc_acceptance"} {
		var n int
		err := f.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table+" WHERE tenant_id=UNHEX(?)", f.tracker.TenantID).Scan(&n)
		if err != nil || n != want {
			t.Fatal(table, n, err)
		}
	}
}
func TestFrequencyAcceptance(t *testing.T) {
	f := fixture(t)
	c := f.scope.Expected
	first := c.ExpiresAt.Add(-time.Minute - time.Nanosecond)
	f.send(t, first, f.sealed, c.EventKey(), 202)
	_, e := f.db.ExecContext(t.Context(), "CREATE TRIGGER reject_reinsert BEFORE INSERT ON ssp_delivery_event FOR EACH ROW BEGIN IF NEW.tenant_id=UNHEX('"+c.TenantID+"') THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='no reinsert'; END IF; END")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if _, e := f.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TRIGGER reject_reinsert"); e != nil {
			t.Error(e)
		}
	})
	f.send(t, first.Add(time.Second), f.sealed, c.EventKey(), 200)
	f.counts(t, 1)
	var accepted, deadline int64
	err := f.db.QueryRowContext(t.Context(), `SELECT f.accepted_ns,f.deadline_ns FROM fc_acceptance f
JOIN ssp_delivery_event e USING(tenant_id,event_id)
JOIN ssp_billable_outbox b USING(tenant_id,event_id)
JOIN publisher_payable_ledger p ON p.tenant_id=f.tenant_id AND p.source_event_id=f.event_id
WHERE f.tenant_id=UNHEX(?) AND f.auction_id=? AND f.bid_id=? AND f.imp_id=? AND p.amount_micros=4200
AND e.occurred_at='2025-01-01 00:00:00' AND f.hold_ref=? AND f.opportunity=? AND f.gen=4 AND f.policy_ver=7`,
		c.TenantID, c.AuctionID, c.BidID, c.ImpID, f.scope.Hold[:], f.scope.Opportunity[:]).Scan(&accepted, &deadline)
	if err != nil || accepted != first.UnixNano() || deadline != c.ExpiresAt.UnixNano() {
		t.Fatal(accepted, deadline, err)
	}
	f.scope.Generation++
	f.send(t, first.Add(time.Second), f.sealed, c.EventKey(), 503)
	f.counts(t, 1)
}

func TestFrequencyReject(t *testing.T) {
	f := fixture(t)
	c := f.scope.Expected
	at := c.ExpiresAt.Add(-time.Second)
	f.send(t, c.ExpiresAt, f.sealed, c.EventKey(), 400)
	f.send(t, c.ExpiresAt.Add(time.Second), f.sealed, c.EventKey(), 400)
	f.send(t, at, "bad"+f.sealed, c.EventKey(), 400)
	other, err := f.tracker.Codec.Seal(token.AudienceEvent, c)
	if err != nil {
		t.Fatal(err)
	}
	f.send(t, at, other, c.EventKey(), 400)
	f.send(t, at, f.sealed, "wrong", 400)
	f.scope.Expected.BidID = "other"
	f.send(t, at, f.sealed, c.EventKey(), 400)
	f.scope.Expected = c
	f.scope.Upper = at
	f.send(t, at, f.sealed, c.EventKey(), 400)
	f.scope.Upper = c.ExpiresAt
	f.tracker.TenantID = tenantID
	f.send(t, at, f.sealed, c.EventKey(), 400)
	f.tracker.TenantID = c.TenantID
	f.scope.Hold = [32]byte{}
	f.send(t, at, f.sealed, c.EventKey(), 503)
	f.tracker.Store = nil
	f.send(t, at, f.sealed, c.EventKey(), 503)
	f.counts(t, 0)
}

func TestFrequencyRollback(t *testing.T) {
	f := fixture(t)
	c := f.scope.Expected
	_, err := f.db.ExecContext(t.Context(), `CREATE TRIGGER reject_fact AFTER INSERT ON fc_acceptance FOR EACH ROW BEGIN IF NEW.tenant_id=UNHEX('`+c.TenantID+`') THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fact failure'; END IF; END`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, e := f.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TRIGGER reject_fact"); e != nil {
			t.Error(e)
		}
	})
	f.send(t, c.ExpiresAt.Add(-time.Second), f.sealed, c.EventKey(), 503)
	f.counts(t, 0)
}

func TestFrequencyNoLegacyBackfill(t *testing.T) {
	f := unregistered(t)
	c := f.scope.Expected
	c.ExpiresAt = time.Now().UTC().Add(time.Hour)
	sealed, err := f.tracker.Codec.Seal(token.AudienceEvent, c)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := serve(t, &f.tracker, token.AudienceEvent, sealed)
	if w.Code != 202 {
		t.Fatal(w.Code)
	}
	f.scope.Expected = c
	f.scope.Upper = c.ExpiresAt
	f.scope.TokenDigest = sha256.Sum256([]byte(sealed))
	f.scope.LatestIssue = c.ExpiresAt.Add(-time.Minute)
	if e := f.tracker.RegisterFrequency(t.Context(), f.scope, sealed, time.Now); e == nil {
		t.Fatal("legacy registration")
	}
	if _, e := f.tracker.SealFrequency(t.Context(), f.scope, time.Now); e == nil {
		t.Fatal("legacy proof")
	}
	f.send(t, time.Now().UTC(), sealed, c.EventKey(), 503)
	var facts int
	if err = f.db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM fc_acceptance WHERE tenant_id=UNHEX(?)", c.TenantID).Scan(&facts); err != nil || facts != 0 {
		t.Fatal("legacy backfill", facts, err)
	}
}
