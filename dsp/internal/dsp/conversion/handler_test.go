package conversion

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func send(t *testing.T, h *Handler, p Purchase, when time.Time) int {
	t.Helper()
	body, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	stamp := strconv.FormatInt(when.Unix(), 10)
	r := httptest.NewRequestWithContext(t.Context(), "POST", Path, bytes.NewReader(body))
	r.Header.Set("X-OpenAds-Time", stamp)
	mac := hmac.New(sha256.New, make([]byte, 32))
	mac.Write([]byte("POST\n" + Path + "\n" + h.tenant + "\n" + h.advertiser + "\n" + stamp + "\n"))
	mac.Write(body)
	r.Header.Set("X-OpenAds-Signature", hex.EncodeToString(mac.Sum(nil)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestRejectBeforeStorage(t *testing.T) {
	h, err := New(&sql.DB{}, strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	if send(t, h, Purchase{}, time.Now().Add(-10*time.Minute)) != 401 {
		t.Fatal("stale")
	}
	if send(t, h, Purchase{}, time.Now()) != 400 {
		t.Fatal("empty")
	}
	h.secret[0] = 1
	if send(t, h, Purchase{}, time.Now()) != 401 {
		t.Fatal("bad key")
	}
}

func TestConversionVersions(t *testing.T) {
	dsn := os.Getenv("DSP_MARIADB_TEST_DSN")
	if dsn == "" {
		t.Skip("requires MariaDB")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	var tenant [16]byte
	rand.Read(tenant[:])
	h, err := New(db, hex.EncodeToString(tenant[:]), strings.Repeat("a", 32), strings.Repeat("0", 64))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.ExecContext(t.Context(), "DELETE FROM dsp_conversion WHERE tenant_id=?", tenant[:]); err != nil {
			t.Error(err)
		}
	}()
	now := time.Now().UTC().Truncate(time.Microsecond)
	p := Purchase{strings.Repeat("a", 64), 2, strings.Repeat("b", 32), now, "USD", 230000000, 20000000}
	for _, tc := range []struct {
		v      uint32
		refund int64
		want   int
	}{
		{2, 20000000, 202}, {1, 0, 202}, {2, 20000000, 200}, {2, 0, 409}, {3, 0, 409}, {3, 230000001, 400}, {3, 230000000, 202},
	} {
		p.Version, p.Refunded = tc.v, tc.refund
		if got := send(t, h, p, now); got != tc.want {
			t.Fatalf("%+v got %d", tc, got)
		}
	}
	p.Click = strings.Repeat("c", 32)
	if send(t, h, p, now) != 409 {
		t.Fatal("changed click")
	}
}

func TestRecordBoundary(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	p := Purchase{strings.Repeat("a", 64), 1, strings.Repeat("b", 32), now, "USD", 10, 0}
	tenant, adv, key := strings.Repeat("a", 32), strings.Repeat("b", 32), strings.Repeat("0", 64)
	if _, err := New(nil, tenant, adv, key); err == nil {
		t.Fatal("nil db")
	}
	db, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	h, err := New(db, tenant, adv, key)
	if err != nil {
		t.Fatal(err)
	}
	if send(t, h, p, now) != 503 {
		t.Fatal("closed database")
	}
	for _, tc := range []struct {
		result  outcome
		failure error
		want    int
	}{
		{accepted, nil, 202}, {replay, nil, 200}, {conflict, nil, 409}, {accepted, context.Canceled, 503}, {0, nil, 503},
	} {
		called := 0
		h.record = func(ctx context.Context, got Purchase) (outcome, error) {
			called++
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) > 2*time.Second || got != p {
				t.Fatal(deadline, got)
			}
			return tc.result, tc.failure
		}
		if got := send(t, h, p, now); got != tc.want || called != 1 {
			t.Fatal(got, called)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", Path, strings.NewReader(strings.Repeat("x", 4097)))
	r.Header.Set("X-OpenAds-Time", strconv.FormatInt(now.Unix(), 10))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 413 {
		t.Fatal(w.Code)
	}
}

func TestRecordDecision(t *testing.T) {
	failure := &mysql.MySQLError{Number: 1213}
	if dup, err := classifyInsert(failure); dup || !errors.Is(err, failure) {
		t.Fatal(dup, err)
	}
	for _, tc := range []struct {
		insert    error
		conflicts int
		want      outcome
	}{
		{nil, 1, conflict}, {&mysql.MySQLError{Number: 1062}, 1, conflict}, {&mysql.MySQLError{Number: 1062}, 0, replay}, {nil, 0, accepted},
	} {
		dup, err := classifyInsert(tc.insert)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		got, err := finishRecord(dup, tc.conflicts, func() error { calls++; return failure })
		if got != tc.want || (tc.want == accepted && (calls != 1 || !errors.Is(err, failure))) || (tc.want != accepted && (calls != 0 || err != nil)) {
			t.Fatal(got, calls, err)
		}
	}
}

// failedWrite only supports an aborted transaction. No statement can succeed.
type failedWrite struct{ rolledBack bool }

func (f *failedWrite) Connect(context.Context) (driver.Conn, error) { return f, nil }
func (f *failedWrite) Driver() driver.Driver                        { return f }
func (f *failedWrite) Open(string) (driver.Conn, error)             { return f, nil }
func (f *failedWrite) Close() error                                 { return nil }
func (f *failedWrite) Begin() (driver.Tx, error)                    { return f, nil }
func (f *failedWrite) Prepare(string) (driver.Stmt, error)          { return nil, driver.ErrSkip }
func (f *failedWrite) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, context.DeadlineExceeded
}
func (f *failedWrite) Commit() error   { panic("commit after failed write") }
func (f *failedWrite) Rollback() error { f.rolledBack = true; return nil }

func TestWriteFailureRollsBack(t *testing.T) {
	f := new(failedWrite)
	db := sql.OpenDB(f)
	_, err := (sqlRecorder{db, "tenant", "advertiser"}).record(t.Context(), Purchase{})
	if closeErr := db.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if !errors.Is(err, context.DeadlineExceeded) || !f.rolledBack {
		t.Fatal(err, f.rolledBack)
	}
}
