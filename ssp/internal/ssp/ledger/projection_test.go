//go:build projectionlive

package ledger_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/go-sql-driver/mysql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
)

func execProjection(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}
func projectionCount(t *testing.T, db *sql.DB, want int, q string, args ...any) {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), q, args...).Scan(&n); err != nil || n != want {
		t.Fatalf("count %d want %d err %v", n, want, err)
	}
}
func projector(t *testing.T, s *ledger.Store) *ledger.Projector {
	t.Helper()
	p, err := s.SyntheticProjector(os.Getenv("PROJECTION_CH"), os.Getenv("PROJECTION_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func requireProjection(t *testing.T) {
	t.Helper()
	cfg, err := mysql.ParseDSN(os.Getenv("SSP_MARIADB_TEST_DSN"))
	if err != nil || cfg.User != "probe" || cfg.DBName != "supply" || cfg.Passwd == "" || cfg.Passwd != os.Getenv("PROJECTION_PASSWORD") || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || !strings.HasPrefix(os.Getenv("PROJECTION_CH"), "127.0.0.1:") {
		t.Fatal("isolated runner required")
	}
}
func TestProjectionCommit(t *testing.T) {
	requireProjection(t)
	s, db, tenant := newStore(t)
	ctx := t.Context()
	imp := sampleImpression(t)
	execProjection(t, db, "CREATE TRIGGER reject_projection BEFORE INSERT ON synthetic_event_outbox FOR EACH ROW SIGNAL SQLSTATE '45000'")
	if _, err := s.RecordImpression(ctx, imp); err == nil {
		t.Fatal("accepted without outbox")
	}
	execProjection(t, db, "DROP TRIGGER reject_projection")
	for _, table := range []string{"publisher_payable_ledger", "ssp_billable_outbox", "ssp_delivery_event", "synthetic_stream"} {
		projectionCount(t, db, 0, "SELECT count(*) FROM "+table+" WHERE tenant_id=UNHEX(?)", tenant)
	}
	first, err := s.RecordImpression(ctx, imp)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.RecordImpression(ctx, imp)
	if err != nil || again.Status != "duplicate" || again.EventID != first.EventID {
		t.Fatal("source replay")
	}
	projectionCount(t, db, 1, "SELECT count(*) FROM synthetic_event_outbox WHERE tenant_id=UNHEX(?)", tenant)
	p := projector(t, s)
	if err := p.Step(ctx); err != nil {
		t.Fatal(err)
	}
	if err := p.Step(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("unexpected second row")
	}
	projectionCount(t, db, 1, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
	checkProjected(t, tenant, first.EventID)
}

func checkProjected(t *testing.T, tenant, id string) {
	t.Helper()
	data := analytics(t, "SELECT payload FROM synthetic_events WHERE tenant='"+tenant+"' AND source='ssp' AND event_id='"+id+"' FORMAT TabSeparatedRaw")
	var e struct {
		Tenant   string
		Amount   int64 `json:"amount_micros"`
		Currency string
		Policy   uint64 `json:"policy_version"`
	}
	if json.Unmarshal(data, &e) != nil || e.Tenant != tenant || e.Amount != 2500 || e.Currency != "USD" || e.Policy != 3 {
		t.Fatal("incorrect fact")
	}
	for _, marker := range []string{"reservation-token", "dsp.example.com", "subject_ref", "segments"} {
		if strings.Contains(string(data), marker) {
			t.Fatal("forbidden payload")
		}
	}
}

func analytics(t *testing.T, statement string) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+os.Getenv("PROJECTION_CH")+"/?wait_end_of_query=1", strings.NewReader(statement))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("probe", os.Getenv("PROJECTION_PASSWORD"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != 200 {
		t.Fatal("analytics failed")
	}
	return data
}

func TestProjectionQuarantine(t *testing.T) {
	requireProjection(t)
	for _, tc := range []string{"unknown-version", "conflict", "corrupt", "extra", "missing"} {
		t.Run(tc, func(t *testing.T) {
			s, db, tenant := newStore(t)
			imp := sampleImpression(t)
			first, err := s.RecordImpression(t.Context(), imp)
			if err != nil {
				t.Fatal(err)
			}
			imp.BidID = "bid-2"
			if _, err := s.RecordImpression(t.Context(), imp); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "unknown-version":
				execProjection(t, db, `UPDATE synthetic_event_outbox SET payload=JSON_SET(payload,'$.schema_version',2),digest=UNHEX(SHA2(payload,256)) WHERE tenant_id=UNHEX(?) AND seq=1`, tenant)
			case "extra":
				execProjection(t, db, `UPDATE synthetic_event_outbox SET payload=JSON_SET(payload,'$.user','canary'),digest=UNHEX(SHA2(payload,256)) WHERE tenant_id=UNHEX(?) AND seq=1`, tenant)
			case "missing":
				execProjection(t, db, `UPDATE synthetic_event_outbox SET payload=JSON_REMOVE(payload,'$.currency','$.amount_micros'),digest=UNHEX(SHA2(payload,256)) WHERE tenant_id=UNHEX(?) AND seq=1`, tenant)
			case "corrupt":
				execProjection(t, db, "UPDATE synthetic_event_outbox SET payload='{}' WHERE tenant_id=UNHEX(?) AND seq=1", tenant)
			case "conflict":
				analytics(t, "INSERT INTO synthetic_raw VALUES ('"+tenant+"','ssp','"+first.EventID+"','{}')")
			}
			p := projector(t, s)
			for range 2 {
				if err := p.Step(t.Context()); !errors.Is(err, ledger.ErrQuarantined) {
					t.Fatalf("not quarantined: %v", err)
				}
			}
			projectionCount(t, db, 0, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
			projectionCount(t, db, 1, "SELECT count(*) FROM synthetic_event_outbox WHERE tenant_id=UNHEX(?) AND state='quarantined' AND seq=1", tenant)
			if string(analytics(t, "SELECT count() FROM synthetic_raw WHERE tenant='"+tenant+"' AND payload!='{}'")) != "0\n" {
				t.Fatal("published past conflict")
			}
		})
	}
}

// Relay the real insert and discard only its response after ClickHouse commits.
func lostReply(t *testing.T, s *ledger.Store) {
	t.Helper()
	var inserted atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), "POST", "http://"+os.Getenv("PROJECTION_CH")+r.RequestURI, bytes.NewReader(b))
		if err != nil {
			t.Error(err)
			return
		}
		req.Header = r.Header.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		data, err := io.ReadAll(resp.Body)
		if resp.Body.Close() != nil || err != nil || resp.StatusCode != 200 {
			t.Error("upstream failure")
			return
		}
		if bytes.HasPrefix(b, []byte("INSERT ")) {
			inserted.Store(true)
			panic(http.ErrAbortHandler)
		}
		if _, err := w.Write(data); err != nil {
			t.Error(err)
		}
	}))
	defer proxy.Close()
	p, err := s.SyntheticProjector(proxy.Listener.Addr().String(), os.Getenv("PROJECTION_PASSWORD"))
	if err != nil || p.Step(t.Context()) == nil || !inserted.Load() {
		t.Fatal("expected lost response")
	}
}

func TestProjectionRecovery(t *testing.T) {
	requireProjection(t)
	_, db, _ := newStore(t)
	const tenant = "11111111111111111111111111111111"
	s, err := ledger.NewStore(db, tenant)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("PROJECTION_RESTART") != "yes" {
		imp := sampleImpression(t)
		if _, err := s.RecordImpression(t.Context(), imp); err != nil {
			t.Fatal(err)
		}
		lostReply(t, s)
		projectionCount(t, db, 0, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
		return
	}
	var id string
	if err := db.QueryRowContext(t.Context(), "SELECT lower(hex(event_id)) FROM ssp_delivery_event WHERE tenant_id=UNHEX(?)", tenant).Scan(&id); err != nil {
		t.Fatal(err)
	}
	checkProjected(t, tenant, id)
	if err := projector(t, s).Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	projectionCount(t, db, 1, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
	if string(analytics(t, "SELECT count() FROM synthetic_raw WHERE tenant='"+tenant+"'")) != "1\n" {
		t.Fatal("physical replay")
	}
}

func TestProjectionAckFence(t *testing.T) {
	requireProjection(t)
	a, db, tenant := newStore(t)
	b, _, other := newStore(t)
	ctx := t.Context()
	imp := sampleImpression(t)
	first, err := a.RecordImpression(ctx, imp)
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.RecordImpression(ctx, imp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SyntheticProjector("example.invalid:8123", "test"); err == nil {
		t.Fatal("nonlocal endpoint")
	}
	offline, err := a.SyntheticProjector("127.0.0.1:0", "test")
	if err != nil || offline.Step(ctx) == nil {
		t.Fatal("unavailable sink")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if projector(t, a).Step(cancelled) == nil {
		t.Fatal("cancelled context")
	}
	execProjection(t, db, "CREATE TRIGGER reject_ack BEFORE UPDATE ON synthetic_stream FOR EACH ROW SIGNAL SQLSTATE '45000'")
	if projector(t, a).Step(ctx) == nil {
		t.Fatal("ack failure")
	}
	execProjection(t, db, "DROP TRIGGER reject_ack")
	projectionCount(t, db, 0, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
	checkProjected(t, tenant, first.EventID)
	if err := projector(t, b).Step(ctx); err != nil {
		t.Fatal(err)
	}
	checkProjected(t, other, second.EventID)
	if string(analytics(t, "SELECT count() FROM synthetic_events WHERE tenant='"+other+"' AND event_id='"+first.EventID+"'")) != "0\n" {
		t.Fatal("tenant crossed")
	}
	if err := projector(t, a).Step(ctx); err != nil {
		t.Fatal(err)
	}
	projectionCount(t, db, 1, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
	if string(analytics(t, "SELECT count() FROM synthetic_raw WHERE tenant='"+tenant+"'")) != "1\n" {
		t.Fatal("duplicate after failed ack")
	}
}
