//go:build qualitylive

package ledger_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

type webReceiver struct {
	codec *token.Codec
	now   func() time.Time
	store quality.WebStore
}

func (h webReceiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token  string
		State  quality.State
		Reason string
	}
	var c token.EventClaims
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	now := h.now().UTC()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || h.codec.Open(token.AudienceEvent, input.Token, &c) != nil || c.Expired(now) {
		w.WriteHeader(400)
		return
	}
	if qualityRef(c.TenantID) != h.store.Scope.Tenant || qualityRef(c.PropertyID) != h.store.Scope.Property {
		w.WriteHeader(403)
		return
	}
	err := h.store.Record(r.Context(), ledger.SourceEventKey(c.TenantID, c.AuctionID, c.BidID, c.ImpID, ledger.EventTypeImpression, 1), input.State, input.Reason, now)
	switch {
	case errors.Is(err, quality.ErrConflict):
		w.WriteHeader(409)
	case errors.Is(err, quality.ErrInvalidMeasurement), errors.Is(err, sql.ErrNoRows):
		w.WriteHeader(422)
	case err != nil:
		w.WriteHeader(503)
	default:
		w.WriteHeader(202)
	}
}

func webTokens(t *testing.T, codec *token.Codec, tenant string, imp ledger.Impression) []string {
	t.Helper()
	tokens := make([]string, 0, 10)
	for range 10 {
		c := token.EventClaims{TenantID: tenant, PropertyID: imp.PropertyID, PublisherID: imp.PublisherID, PlacementID: imp.PlacementID,
			AuctionID: randomID(t), BidID: randomID(t), ImpID: imp.ImpID, CreativeID: imp.CreativeID, DSPEndpointID: imp.DSPID,
			Reservation: randomID(t), BillableMicros: int64(imp.AmountMicros), Currency: imp.Currency, BURLTarget: imp.BURLTarget, ExpiresAt: time.Now().Add(3 * time.Minute)}
		raw, err := codec.Seal(token.AudienceEvent, c)
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, raw)
	}
	return tokens
}

func runWeb(t *testing.T, origin string, tokens []string) {
	t.Helper()
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if _, err := fmt.Fprintf(w, `<iframe src="%s/" width="600" height="400"></iframe>`, origin); err != nil {
			t.Error(err)
		}
	}))
	defer parent.Close()
	data, err := json.Marshal(map[string]any{"origin": origin, "parent": parent.URL, "tokens": tokens})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../../../console/scripts/web-observation.mjs")
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.CombinedOutput()
	for _, raw := range tokens {
		if bytes.Contains(output, []byte(raw)) {
			t.Fatal("token leaked to browser output")
		}
	}
	t.Log(string(output))
	if err != nil {
		t.Fatal(err)
	}
}

func TestWebObservation(t *testing.T) {
	if dsn := os.Getenv("SSP_MARIADB_TEST_DSN"); !strings.HasPrefix(dsn, "probe:") || !strings.Contains(dsn, "@tcp(127.0.0.1:") || !strings.HasSuffix(dsn, ")/supply?parseTime=true") {
		t.Fatal("isolated supply database required")
	}
	store, db, tenant := newStore(t)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DELETE FROM synthetic_web_sample WHERE tenant_id=UNHEX(?)", tenant); err != nil {
			t.Error(err)
		}
	})
	codec, err := token.NewCodec(randomBytes(t, 32), 1)
	if err != nil {
		t.Fatal(err)
	}
	imp := sampleImpression(t)
	views := quality.WebStore{DB: db, Scope: quality.Scope{Tenant: qualityRef(tenant), Property: qualityRef(imp.PropertyID)}}
	tracker := render.Tracker{TenantID: tenant, Codec: codec, Store: store}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sdk/v1/impressions", func(w http.ResponseWriter, r *http.Request) { tracker.Handle(w, r, token.AudienceEvent) })
	mux.Handle("POST /observe", webReceiver{codec, time.Now, views})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if _, err := io.WriteString(w, `<!doctype html><div style="overflow:hidden;width:150px"><img width="300" height="250" style="display:block" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='300' height='250'%3E%3Crect width='300' height='250' fill='blue'/%3E%3C/svg%3E"></div>`); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	tokens := webTokens(t, codec, tenant, imp)
	rejectUnbound(t, srv.URL, tokens[0], webTokens(t, codec, randomID(t), imp)[0])
	runWeb(t, srv.URL, tokens)
	late := httptest.NewServer(webReceiver{codec, func() time.Time { return time.Now().Add(time.Minute) }, views})
	defer late.Close()
	rejectUnbound(t, late.URL, tokens[0], webTokens(t, codec, randomID(t), imp)[0])
	checkWeb(t, views, codec, tokens[0])
}

func checkWeb(t *testing.T, s quality.WebStore, codec *token.Codec, raw string) {
	t.Helper()
	var c token.EventClaims
	if err := codec.Open(token.AudienceEvent, raw, &c); err != nil {
		t.Fatal(err)
	}
	key := ledger.SourceEventKey(c.TenantID, c.AuctionID, c.BidID, c.ImpID, ledger.EventTypeImpression, 1)
	if err := s.Record(t.Context(), key, quality.Viewable, "sample", time.Now().UTC().Add(time.Minute)); !errors.Is(err, quality.ErrInvalidMeasurement) {
		t.Fatal("late change accepted")
	}
	other := s
	other.Scope.Tenant = quality.Ref{9}
	if err := other.Record(t.Context(), key, quality.Viewable, "sample", time.Now().UTC()); err == nil {
		t.Fatal("foreign observation")
	}
	if empty, err := other.Report(t.Context()); err != nil || empty != (quality.Counts{}) {
		t.Fatal("cross-tenant report")
	}
	checkStored(t, s)
	counts, err := s.Report(t.Context())
	if err != nil || counts != (quality.Counts{Booked: 10, Measured: 6, Viewed: 4}) {
		t.Fatal(counts, err)
	}
	v, m := counts.Rates()
	t.Logf("viewability=4/6 %.4f measurement=6/10 %.4f", *v, *m)
	for _, table := range []string{"ssp_delivery_event", "ssp_billable_outbox", "publisher_payable_ledger", "synthetic_web_sample"} {
		var n int
		if err := s.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table+" WHERE tenant_id=?", s.Scope.Tenant[:]).Scan(&n); err != nil || n != 10 {
			t.Fatal(table, n, err)
		}
	}
	var amount int
	if err := s.DB.QueryRowContext(t.Context(), "SELECT SUM(amount_micros) FROM publisher_payable_ledger WHERE tenant_id=?", s.Scope.Tenant[:]).Scan(&amount); err != nil || amount != 25000 {
		t.Fatal("payable", amount, err)
	}
	t.Log("event/payable/outbox/sample 10/10/10/10 amount=25000")
}

func rejectUnbound(t *testing.T, url, unbooked, foreign string) {
	t.Helper()
	for raw, want := range map[string]int{"invalid": 400, unbooked: 422, foreign: 403} {
		buf, err := json.Marshal(map[string]string{"token": raw, "state": "viewable", "reason": "sample"})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/observe", bytes.NewReader(buf))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.Body.Close() != nil || res.StatusCode != want {
			t.Fatal("unexpected preflight response", res.StatusCode)
		}
	}
}

func checkStored(t *testing.T, s quality.WebStore) {
	t.Helper()
	var matched int
	err := s.DB.QueryRowContext(t.Context(), `SELECT COUNT(DISTINCT measurement_id)
 FROM synthetic_web_sample q JOIN ssp_delivery_event e
 ON q.tenant_id=e.tenant_id AND q.event_ref=e.event_id AND q.property_id=e.property_id
 WHERE q.tenant_id=? AND q.property_id=? AND q.policy_version=1 AND q.observed_at>=e.received_at
 AND q.observed_at<q.expires_at AND q.expires_at=DATE_ADD(e.received_at, INTERVAL 30 SECOND)
 AND q.state IN ('viewable','not_viewable','unmeasurable')`, s.Scope.Tenant[:], s.Scope.Property[:]).Scan(&matched)
	if err != nil || matched != 10 {
		t.Fatal("terminal event bindings", matched, err)
	}
}
