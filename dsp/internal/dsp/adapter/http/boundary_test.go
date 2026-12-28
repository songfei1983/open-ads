package http_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	adapterHTTP "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

func TestRenderTenantAsset(t *testing.T) {
	const id = "abcdef0123456789abcdef0123456789"
	store, err := assets.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, store)
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	meta, err := store.Put(t.Context(), id, bytes.NewReader(data.Bytes()), "")
	if err != nil {
		t.Fatal(err)
	}
	creative := domain.Creative{ID: id, Active: true, AssetMeta: domain.AssetMeta{MIMEType: meta.MIMEType, Hash: meta.SHA256}}
	if err := snapshot.Register(&snapshot.Manifest{Version: fmt.Sprintf("render-%d", time.Now().UnixNano()), Creatives: map[string]domain.Creative{id: creative}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tenant, key string
		installed   bool
		status      int
	}{
		{id, strings.ToUpper(id), true, 404}, {id, strings.Repeat("b", 32), true, 404},
		{id, id, false, 503}, {"", id, true, 404}, {strings.Repeat("a", 32), id, true, 404},
		{"ABCDEF01-2345-6789-ABCD-EF0123456789", id, true, 200},
	} {
		srv := adapterHTTP.NewServer(&config.Config{AdminTenantID: tc.tenant}, slog.Default())
		if tc.installed {
			srv.SetAssetStore(store)
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/render/v1/"+tc.key, nil))
		if w.Code != tc.status {
			t.Fatalf("%+v: got %d", tc, w.Code)
		}
		if tc.status == 200 {
			if !bytes.Equal(w.Body.Bytes(), data.Bytes()) || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
				t.Fatalf("render headers=%v size=%d", w.Header(), w.Body.Len())
			}
		} else if bytes.Contains(w.Body.Bytes(), data.Bytes()) {
			t.Fatal("disclosed asset")
		}
	}
}

func TestRejectedNoticeSkipsStore(t *testing.T) {
	codec, token := signedLossFixture(t)
	srv := newTestServer()
	srv.SetTokenCodec(codec)
	srv.SetSettlementStore(lossStoreFunc(func(context.Context, lease.SettlementParams) error { t.Fatal("unexpected settlement"); return nil }))
	for _, tc := range []struct{ bid, ref, currency, code string }{
		{"bid", "broken", "USD", "invalid_token"}, {"other", token, "USD", "invalid_request"}, {"bid", token, "EUR", "currency_mismatch"},
	} {
		body := fmt.Sprintf(`{"event_id":"event","source_event_key":"source","reservation_ref":%q,"currency":%q,"amount_micros":7}`, tc.ref, tc.currency)
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", "/rtb/v1/billable/"+tc.bid, strings.NewReader(body)))
		if w.Code != 400 || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("%s: %d %s", tc.code, w.Code, w.Body)
		}
	}
}

func TestSettlementFailuresRemainRetryableAtHandler(t *testing.T) {
	codec, token := signedLossFixture(t)
	for _, kind := range []string{"loss", "billable"} {
		for _, tc := range []struct {
			err    error
			status int
		}{
			{lease.ErrReservationConflict, 409}, {lease.ErrSettlementExpired, 410}, {lease.ErrInvalidSettlement, 422}, {context.Canceled, 500}, {context.DeadlineExceeded, 500},
		} {
			srv := newTestServer()
			srv.SetTokenCodec(codec)
			calls := 0
			srv.SetSettlementStore(lossStoreFunc(func(_ context.Context, p lease.SettlementParams) error {
				calls++
				checkSettlement(t, kind, p)
				if calls == 1 {
					return tc.err
				}
				return nil
			}))
			body := fmt.Sprintf(`{"event_id":"event","source_event_key":" source ","reservation_ref":%q,"bid_id":"bid","amount_micros":7,"currency":"USD","occurred_at":"1970-01-01T00:00:01Z"}`, token)
			success := 204
			if kind == "loss" {
				success = 200
			}
			for _, want := range []int{tc.status, success} {
				w := httptest.NewRecorder()
				srv.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", "/rtb/v1/"+kind+"/bid", strings.NewReader(body)))
				if w.Code != want {
					t.Fatalf("%s %v: %d %s", kind, tc.err, w.Code, w.Body)
				}
			}
			if calls != 2 {
				t.Fatalf("%s calls=%d", kind, calls)
			}
		}
	}
}

func TestSeatRejectionSkipsDecision(t *testing.T) {
	srv := adapterHTTP.NewServer(&config.Config{InboundSeats: []config.InboundSeat{{SeatID: "a", APIKey: seatSecretA}}, InboundSignatureTTL: time.Minute, BidTimeout: time.Second}, slog.Default())
	srv.SetReady(true)
	probe := new(deadlineProbe)
	srv.SetDecisioner(probe)
	const body = `{"id":"req","imp":[{"id":"1"}]}`
	for _, secret := range []string{seatSecretB, seatSecretA} {
		req := signedSeatBidRequest(t, "http://example.test", "a", secret, body, time.Now())
		for i := 0; i < 2; i++ {
			probe.deadline = time.Time{}
			r := httptest.NewRequestWithContext(t.Context(), "POST", "/openrtb2/bid", strings.NewReader(body))
			r.Header = req.Header.Clone()
			r.Host = req.URL.Host
			w := httptest.NewRecorder()
			srv.Handler().ServeHTTP(w, r)
			allowed := secret == seatSecretA && i == 0
			if allowed == probe.deadline.IsZero() || (!allowed && w.Code != 401) || (allowed && w.Code != 200) {
				t.Fatalf("allowed=%t status=%d decision=%v", allowed, w.Code, probe.deadline)
			}
		}
	}
}

func checkSettlement(t *testing.T, kind string, p lease.SettlementParams) {
	t.Helper()
	if p.TenantID != "tenant" || p.ReservationID != "res" || p.BidID != "bid" {
		t.Fatalf("wrong identity %+v", p)
	}
	if kind == "billable" && (p.ActualAmount != 7 || p.SourceEventKey != "source" || p.OccurredAt.Unix() != 1) {
		t.Fatalf("wrong charge %+v", p)
	}
	if kind == "loss" && (p.ActualAmount != 0 || p.SourceEventKey != "loss:bid") {
		t.Fatalf("wrong release %+v", p)
	}
}
