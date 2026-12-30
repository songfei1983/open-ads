//go:build qualitylive

package ledger_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

// Only the committed ledger outcome can trigger this synthetic observation.
type shadowStore struct {
	*ledger.Store
	tenant       quality.Ref
	observations chan quality.Decision
}

func (s shadowStore) RecordImpression(ctx context.Context, imp ledger.Impression) (ledger.ImpressionResult, error) {
	result, err := s.Store.RecordImpression(ctx, imp)
	if err == nil {
		now := time.Now().UTC()
		e := quality.Event{Scope: quality.Scope{Tenant: s.tenant, Property: qualityRef(imp.PropertyID)}, EventRef: qualityRef(result.EventID), Evidence: quality.Ref{1}, ObservedAt: now, Status: result.Status, KnownBot: true}
		s.observations <- (quality.Shadow{Version: 1}).Evaluate(e, now)
	}
	return result, err
}

func qualityRef(id string) (ref quality.Ref) {
	if len(id) != hex.EncodedLen(len(ref)) {
		return quality.Ref{}
	}
	if _, err := hex.Decode(ref[:], []byte(id)); err != nil {
		return quality.Ref{}
	}
	return ref
}

func postQuality(t *testing.T, url, raw string, want int) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"event_token": raw, "status": "duplicate", "event_id": "untrusted"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url+"/sdk/v1/impressions", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Body.Close() != nil || res.StatusCode != want {
		t.Fatalf("status %d, want %d", res.StatusCode, want)
	}
}

func TestQualityReplay(t *testing.T) {
	if dsn := os.Getenv("SSP_MARIADB_TEST_DSN"); !strings.HasPrefix(dsn, "probe:") || !strings.Contains(dsn, "@tcp(127.0.0.1:") || !strings.HasSuffix(dsn, ")/supply?parseTime=true") {
		t.Fatal("isolated supply database required")
	}
	store, db, tenant := newStore(t)
	codec, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	observed := make(chan quality.Decision, 4)
	tracker := render.Tracker{TenantID: tenant, Codec: codec, Store: shadowStore{store, qualityRef(tenant), observed}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sdk/v1/impressions", func(w http.ResponseWriter, r *http.Request) { tracker.Handle(w, r, token.AudienceEvent) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	imp := sampleImpression(t)
	claims := token.EventClaims{TenantID: tenant, PublisherID: imp.PublisherID, PropertyID: imp.PropertyID, PlacementID: imp.PlacementID, AuctionID: imp.AuctionID, BidID: imp.BidID, ImpID: imp.ImpID, CreativeID: imp.CreativeID, DSPEndpointID: imp.DSPID, Reservation: imp.ReservationRef, BillableMicros: int64(imp.AmountMicros), Currency: imp.Currency, BURLTarget: imp.BURLTarget, ExpiresAt: time.Now().Add(time.Minute)}
	raw, err := codec.Seal(token.AudienceEvent, claims)
	if err != nil {
		t.Fatal(err)
	}
	postQuality(t, srv.URL, "invalid", 400)
	postQuality(t, srv.URL, raw, 202)
	postQuality(t, srv.URL, raw, 200)
	if len(observed) != 2 {
		t.Fatal("unexpected number of observations")
	}
	a, b := <-observed, <-observed
	if a.Outcome != quality.Block || a.EventRef != b.EventRef || a.Scope.Property != qualityRef(imp.PropertyID) || !b.Duplicate || len(b.GIVT)+len(b.SIVT) != 0 {
		t.Fatal("incorrect shadow decisions")
	}
	checkImpressionCounts(t, db, tenant)
	entries, err := store.ListPayable(t.Context(), 10)
	if err != nil || len(entries) != 1 || entries[0].AmountMicros != int64(imp.AmountMicros) {
		t.Fatal("payable changed")
	}
	t.Log("400/202/200; one shadow block, replay unscored; event/payable/outbox 1/1/1, 2500 micros")
}
