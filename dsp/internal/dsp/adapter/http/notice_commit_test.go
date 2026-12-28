package http_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	adapterHTTP "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

type noticeStore struct {
	commit func(context.Context) error
}

func (s noticeStore) RecordWinNotice(ctx context.Context, _ lease.WinNotice) error {
	return s.commit(ctx)
}

func (s noticeStore) SettleReservation(ctx context.Context, _ lease.SettlementParams) error {
	return s.commit(ctx)
}

func TestSignedWinCommitSurvivesCallerDisconnect(t *testing.T) {
	codec, ref := signedLossFixture(t)
	srv := newTestServer()
	srv.SetTokenCodec(codec)
	parent, stop := context.WithTimeout(t.Context(), 800*time.Millisecond)
	defer stop()
	parentDeadline, _ := parent.Deadline()
	called := false
	srv.SetSettlementStore(noticeStore{func(tx context.Context) error {
		called = true
		stop()
		if d, ok := tx.Deadline(); !ok || d.After(parentDeadline) {
			t.Error("lost earlier deadline")
		}
		return tx.Err()
	}})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequestWithContext(parent, "GET", "/rtb/v1/win/bid?ref="+ref, nil))
	if !called || w.Code != 200 {
		t.Fatalf("called=%t status=%d", called, w.Code)
	}
}

func TestSignedNoticeOverlappingRetry(t *testing.T) {
	for _, kind := range []string{"win", "loss"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				codec, ref := signedLossFixture(t)
				srv := newTestServer()
				srv.SetTokenCodec(codec)
				var calls atomic.Int32
				ready := make(chan struct{})
				srv.SetSettlementStore(noticeStore{func(ctx context.Context) error {
					calls.Add(1)
					select {
					case <-ready:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				}})
				result := make(chan int, 2)
				run := func() {
					w := httptest.NewRecorder()
					srv.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/rtb/v1/"+kind+"/bid?ref="+ref, nil))
					result <- w.Code
				}
				go run()
				synctest.Wait()
				go run()
				synctest.Wait()
				if len(result) != 0 {
					t.Error("premature acknowledgement")
				}
				close(ready)
				for range 2 {
					if status := <-result; status != 200 {
						t.Errorf("status=%d", status)
					}
				}
				if n := calls.Load(); n != 1 {
					t.Errorf("commits=%d, want 1", n)
				}
				srv.SetSettlementStore(noticeStore{func(context.Context) error { return fmt.Errorf("new attempt") }})
				run()
				if status := <-result; status < 500 {
					t.Error("completed operation cached beyond commit")
				}
			})
		})
	}
}

type lateBid struct {
	lease.Reserver
	cancel   context.CancelFunc
	releases int
}

func (b *lateBid) Decide(ctx context.Context, req decision.Request) (decision.Response, error) {
	b.cancel()
	return decision.Response{Candidate: true, BidID: "expired", ReservationID: "held", Price: 1}, nil
}

func (b *lateBid) Settle(id string, outcome lease.Outcome, actual domain.Micros, _ time.Time) (lease.Reservation, error) {
	if id == "held" && outcome == lease.OutcomeLoss && actual == 0 {
		b.releases++
	}
	return lease.Reservation{}, nil
}

func TestCanceledDecisionCannotPublishReservedBid(t *testing.T) {
	checkCanceledDecision(t, newTestServer())
}

const shadowTenant = "00000000000000000000000000000001"

func TestCanceledDecisionSkipsShadow(t *testing.T) {
	srv := adapterHTTP.NewServer(&config.Config{
		ShadowPath:    "../../prediction/testdata/tenant.json",
		ShadowDigest:  "ad579c58801272cfb3264276b9681fdd0b96575484a94dfd7a92f1eaab777638",
		AdminTenantID: shadowTenant, Environment: "development", BidTimeout: time.Second,
	}, slog.Default())
	srv.SetReady(true)
	checkCanceledDecision(t, srv)
	metrics := httptest.NewRecorder()
	srv.Metrics().Handler(metrics, nil)
	if !strings.Contains(metrics.Body.String(), `shadow_info{state="active"`) || !strings.Contains(metrics.Body.String(), "shadow_scored_total 0\n") {
		t.Fatal("scored canceled bid")
	}
}

func checkCanceledDecision(t *testing.T, srv *adapterHTTP.Server) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bid := &lateBid{cancel: cancel}
	srv.SetDecisioner(bid)
	srv.SetReserver(bid)
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, "POST", "/openrtb2/bid", strings.NewReader(`{"id":"a","imp":[{"id":"1","tagid":"`+shadowTenant+`"}]}`))
	srv.Handler().ServeHTTP(w, req)
	if bid.releases != 1 || strings.Contains(w.Body.String(), "seatbid") || !strings.Contains(w.Body.String(), `"nbr":2`) {
		t.Fatalf("releases=%d body=%s", bid.releases, w.Body.String())
	}
	metrics := httptest.NewRecorder()
	srv.Metrics().Handler(metrics, nil)
	if !strings.Contains(metrics.Body.String(), "open_ads_dsp_decision_canceled_total 1\n") {
		t.Error("cancellation missing")
	}
}
