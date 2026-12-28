package ledger_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
)

func closedLedger(t *testing.T, id string) *ledger.Store {
	t.Helper()
	// A closed pool makes any accidental database access fail deterministically.
	db, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := ledger.NewStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	return store
}
func TestFinanceOperatorFailures(t *testing.T) {
	id := strings.Repeat("a", 32)
	store := closedLedger(t, id)
	handler := ledger.NewAdminHandler(store, "old", " ", " current ")
	const out = "billable-outbox"
	const pay = "publisher-payable"
	resolve := out + "/" + id + ":resolve"
	reverse := pay + "/" + id + ":reversal"
	const reason = `{"reason":"review"}`
	const refund = `{"amount_micros":1,"reason":"review"}`
	for _, tc := range []struct {
		method, path, body, auth string
		want                     int
	}{
		{"OPTIONS", pay, "", "", 204},
		{"GET", pay, "", "", 401},
		{"GET", pay, "", "Bearer wrong", 401},
		{"DELETE", pay, "", "Bearer old", 404},
		{"GET", out + "?status=unknown", "", "Bearer current", 400},
		{"GET", out + "?limit=201", "", "Bearer current", 400},
		{"GET", pay + "?limit=0", "", "Bearer current", 400},
		{"GET", pay + "/audit?limit=x", "", "Bearer current", 400},
		{"GET", pay + "/export?to=bad", "", "Bearer current", 400},
		{"POST", out + "/bad", reason, "Bearer current", 404},
		{"POST", resolve, reason + reason, "Bearer current", 400},
		{"POST", resolve, `{"reason":" "}`, "Bearer current", 400},
		{"POST", out + "/invalid:resolve", reason, "Bearer current", 404},
		{"POST", pay + "/bad", refund, "Bearer current", 404},
		{"POST", reverse, `{"actor":"forged"}`, "Bearer current", 400},
		{"POST", reverse, "{}", "Bearer current", 400},
		{"POST", reverse, reason, "Bearer current", 422},
		{"GET", out, "", "Bearer current", 503},
		{"GET", pay, "", "Bearer current", 503},
		{"GET", pay + "/audit", "", "Bearer current", 503},
		{"GET", pay + "/export?from=2026-01-01T00:00:00Z&to=2026-01-02T00:00:00Z", "", "Bearer current", 503},
		{"POST", resolve, reason, "Bearer current", 503},
		{"POST", reverse, refund, "Bearer current", 503},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, "/admin/v1/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", tc.auth)
		w := httptest.NewRecorder()
		w.Header().Set("X-Request-ID", "probe")
		handler.ServeHTTP(w, req)
		if w.Code != tc.want || strings.Contains(w.Body.String(), "database is closed") || (tc.want >= 400 && !strings.Contains(w.Body.String(), `"request_id":"probe"`)) {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
	w := httptest.NewRecorder()
	ledger.NewAdminHandler(store, " ").ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/"+pay, nil))
	if w.Code != 503 {
		t.Fatalf("unconfigured operator API: %d", w.Code)
	}
}
