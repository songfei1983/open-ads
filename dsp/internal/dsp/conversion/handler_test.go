package conversion

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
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
