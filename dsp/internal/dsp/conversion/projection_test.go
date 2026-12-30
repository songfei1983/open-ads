//go:build projectionlive

package conversion

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/identity/projection"
)

func liveDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DSP_MARIADB_TEST_DSN")
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.User != "probe" || cfg.DBName != "demand" || cfg.Passwd == "" || cfg.Passwd != os.Getenv("PROJECTION_PASSWORD") || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || !strings.HasPrefix(os.Getenv("PROJECTION_CH"), "127.0.0.1:") {
		t.Fatal("isolated runner required")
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
func liveStream(t *testing.T, db *sql.DB, tenant string) *projection.Projector {
	t.Helper()
	p, err := projection.New(db, tenant, "dsp", os.Getenv("PROJECTION_CH"), os.Getenv("PROJECTION_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func liveSender(t *testing.T, db *sql.DB, tenant string) func(uint32, int64, int) {
	t.Helper()
	h, err := New(db, tenant, strings.Repeat("a", 32), strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST "+Path, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return func(version uint32, refunded int64, status int) {
		t.Helper()
		p := Purchase{strings.Repeat("c", 64), version, strings.Repeat("d", 32), time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), "USD", 6000, refunded}
		body, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, h.secret)
		mac.Write([]byte("POST\n" + Path + "\n" + tenant + "\n" + h.advertiser + "\n" + stamp + "\n"))
		mac.Write(body)
		req, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+Path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-OpenAds-Time", stamp)
		req.Header.Set("X-OpenAds-Signature", hex.EncodeToString(mac.Sum(nil)))
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Body.Close() != nil || resp.StatusCode != status {
			t.Fatalf("v%d got %d want %d", version, resp.StatusCode, status)
		}
	}
}

func scalar(t *testing.T, db *sql.DB, q, tenant string, want int) {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), q, tenant).Scan(&n); err != nil || n != want {
		t.Fatalf("%s: %d want %d err %v", q, n, want, err)
	}
}

func execSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func TestProjectionRollback(t *testing.T) {
	db := liveDB(t)
	tenant := strings.Repeat("1", 32)
	post := liveSender(t, db, tenant)
	execSQL(t, db, "CREATE TRIGGER reject_analysis BEFORE INSERT ON synthetic_event_outbox FOR EACH ROW SIGNAL SQLSTATE '45000'")
	post(1, 0, 503)
	execSQL(t, db, "DROP TRIGGER reject_analysis")
	for _, table := range []string{"dsp_conversion", "synthetic_stream", "synthetic_order", "synthetic_event_outbox"} {
		scalar(t, db, "SELECT count(*) FROM "+table+" WHERE tenant_id=UNHEX(?)", tenant, 0)
	}
	post(1, 0, 202)
	post(1, 0, 200)
	post(1, 100, 409)
	scalar(t, db, "SELECT tail FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant, 1)
}

func queryCH(t *testing.T, q string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", "http://"+os.Getenv("PROJECTION_CH")+"/?wait_end_of_query=1", strings.NewReader(q))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("probe", os.Getenv("PROJECTION_PASSWORD"))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	if res.Body.Close() != nil || err != nil || res.StatusCode != 200 {
		t.Fatal("analytics error")
	}
	return strings.TrimSpace(string(data))
}
func next(t *testing.T, p *projection.Projector) {
	t.Helper()
	if err := p.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestProjectionVersions(t *testing.T) {
	db := liveDB(t)
	a, b := strings.Repeat("2", 32), strings.Repeat("3", 32)
	post := liveSender(t, db, a)
	post(2, 400, 202)
	post(1, 0, 202)
	post(2, 400, 200)
	post(2, 500, 409)
	post(3, 200, 409)
	p := liveStream(t, db, a)
	next(t, p)
	next(t, p)
	post(4, 1000, 202)
	post(3, 800, 202)
	next(t, p)
	if !errors.Is(p.Step(t.Context()), sql.ErrNoRows) {
		t.Fatal("unexpected extra fact")
	}
	scalar(t, db, "SELECT count(*) FROM dsp_conversion WHERE tenant_id=UNHEX(?)", a, 4)
	for _, table := range []string{"advertiser_spend_ledger", "budget_reservation_settlement", "budget_account"} {
		scalar(t, db, "SELECT count(*) FROM "+table+" WHERE tenant_id=UNHEX(?)", a, 0)
	}
	scalar(t, db, "SELECT gross_micros-refunded_micros FROM dsp_conversion WHERE tenant_id=UNHEX(?) ORDER BY event_version DESC LIMIT 1", a, 5000)
	liveSender(t, db, b)(1, 0, 202)
	next(t, liveStream(t, db, b))
	base := " FROM synthetic_events WHERE source='dsp' AND tenant="
	values := "SELECT arraySort(groupArray(JSONExtractInt(payload,'amount_micros')))"
	if queryCH(t, values+base+"'"+a+"'") != "[-600,-400,6000]" || queryCH(t, values+base+"'"+b+"'") != "[6000]" {
		t.Fatal("delta mismatch")
	}
	purchase := "SELECT event_id" + base + "'" + a + "' AND JSONExtractString(payload,'event_type')='conversion'"
	ref := queryCH(t, purchase)
	if len(ref) != 64 || queryCH(t, "SELECT event_id"+base+"'"+b+"'") != ref {
		t.Fatal("tenant keys")
	}
	if queryCH(t, "SELECT count()"+base+"'"+a+"' AND JSONExtractString(payload,'conversion_event_id')='"+ref+"'") != "2" {
		t.Fatal("unlinked refund")
	}
}

func TestProjectionQuarantine(t *testing.T) {
	db := liveDB(t)
	for i, tc := range []string{"version", "conflict", "digest", "parent", "extra", "metadata", "wrong-source", "unlinked", "zero"} {
		t.Run(tc, func(t *testing.T) {
			tenant := strings.Repeat("456789abcde"[i:i+1], 32)
			post := liveSender(t, db, tenant)
			post(1, 0, 202)
			post(2, 1000, 202)
			p := liveStream(t, db, tenant)
			next(t, p)
			switch tc {
			case "digest":
				execSQL(t, db, "UPDATE synthetic_event_outbox SET payload='{}' WHERE seq=2 AND tenant_id=UNHEX(?)", tenant)
			case "conflict":
				var id string
				if err := db.QueryRowContext(t.Context(), "SELECT lower(hex(event_id)) FROM synthetic_event_outbox WHERE seq=2 AND tenant_id=UNHEX(?)", tenant).Scan(&id); err != nil {
					t.Fatal(err)
				}
				queryCH(t, "INSERT INTO synthetic_raw VALUES ('"+tenant+"','dsp','"+id+"','{}')")
			default:
				changes := map[string]string{"unlinked": "'$.conversion_event_id',REPEAT('0',64)", "zero": "'$.event_type','conversion'", "version": "'$.schema_version',2", "parent": "'$.conversion_event_id','bad'", "extra": "'$.user','forbidden'", "metadata": "'$.bid_id','forged'", "wrong-source": "'$.source','ssp'"}
				execSQL(t, db, "UPDATE synthetic_event_outbox SET payload=JSON_SET(payload,"+changes[tc]+"),digest=UNHEX(SHA2(payload,256)) WHERE seq=2 AND tenant_id=UNHEX(?)", tenant)
			}
			for range 2 {
				if !errors.Is(p.Step(t.Context()), projection.ErrQuarantined) {
					t.Fatal("failed to quarantine")
				}
			}
			scalar(t, db, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant, 1)
			scalar(t, db, "SELECT count(*) FROM dsp_conversion WHERE tenant_id=UNHEX(?)", tenant, 2)
		})
	}
}
func TestProjectionRecovery(t *testing.T) {
	db := liveDB(t)
	tenant := strings.Repeat("f", 32)
	p := liveStream(t, db, tenant)
	if os.Getenv("PROJECTION_RESTART") != "yes" {
		post := liveSender(t, db, tenant)
		post(1, 0, 202)
		next(t, p)
		post(2, 1000, 202)
		dropRefundReply(t, db, tenant)
		execSQL(t, db, "CREATE TRIGGER reject_checkpoint BEFORE UPDATE ON synthetic_stream FOR EACH ROW SIGNAL SQLSTATE '45000'")
		if err := p.Step(t.Context()); err == nil {
			t.Fatal("advanced after failed ack")
		}
		execSQL(t, db, "DROP TRIGGER reject_checkpoint")
		scalar(t, db, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant, 1)
		return
	}
	next(t, p)
	scalar(t, db, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant, 2)
	if queryCH(t, "SELECT count(),sum(JSONExtractInt(payload,'amount_micros')) FROM synthetic_raw WHERE source='dsp' AND tenant='"+tenant+"'") != "2\t5000" {
		t.Fatal("repeated refund")
	}
}

// Let the real ClickHouse endpoint finish the insert before losing its reply.
func dropRefundReply(t *testing.T, db *sql.DB, tenant string) {
	t.Helper()
	refundProxy(t, db, tenant, func() {})
}

func refundProxy(t *testing.T, db *sql.DB, tenant string, onCommitted func()) {
	t.Helper()
	var written atomic.Bool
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
			written.Store(true)
			onCommitted()
			panic(http.ErrAbortHandler)
		}
		if _, err := w.Write(data); err != nil {
			t.Error(err)
		}
	}))
	defer proxy.Close()
	p, err := projection.New(db, tenant, "dsp", proxy.Listener.Addr().String(), os.Getenv("PROJECTION_PASSWORD"))
	if err != nil || p.Step(t.Context()) == nil || !written.Load() {
		t.Fatal("expected lost response")
	}
	scalar(t, db, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant, 1)
}
