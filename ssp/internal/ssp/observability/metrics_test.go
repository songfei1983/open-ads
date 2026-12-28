package observability

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsExposeAuctionDurationHistogram(t *testing.T) {
	metrics := &Metrics{}
	metrics.ObserveAuction("filled")
	metrics.ObserveAuctionDuration(15 * time.Millisecond)
	recorder := httptest.NewRecorder()
	metrics.Handler(recorder, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body := recorder.Body.String()
	for _, expected := range []string{
		"open_ads_ssp_auction_duration_seconds_count 1\n",
		"open_ads_ssp_auction_duration_seconds_sum 0.015000000\n",
		"open_ads_ssp_auction_duration_seconds_bucket{le=\"0.010\"} 0\n",
		"open_ads_ssp_auction_duration_seconds_bucket{le=\"0.025\"} 1\n",
		"open_ads_ssp_auction_duration_seconds_bucket{le=\"+Inf\"} 1\n",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("metrics output missing %q", expected)
		}
	}
	metrics.ObserveAuction("no_fill")
	metrics.ObserveAuctionDuration(600 * time.Millisecond)
	recorder = httptest.NewRecorder()
	metrics.Handler(recorder, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body = recorder.Body.String()
	if !strings.Contains(body, "open_ads_ssp_auction_duration_seconds_bucket{le=\"+Inf\"} 2\n") ||
		!strings.Contains(body, "open_ads_ssp_auction_duration_seconds_bucket{le=\"0.500\"} 1\n") {
		t.Fatal("over-budget auction was not placed only in the +Inf bucket")
	}
}

func TestMetricsExposeNoticeOutboxState(t *testing.T) {
	metrics := &Metrics{}
	metrics.SetNoticeStats(3, 2, 1500*time.Millisecond, time.Now())
	recorder := httptest.NewRecorder()
	metrics.Handler(recorder, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body := recorder.Body.String()
	for _, expected := range []string{
		"open_ads_ssp_notice_outbox_pending 3\n",
		"open_ads_ssp_notice_outbox_oldest_pending_seconds 1.500\n",
		"open_ads_ssp_notice_outbox_failed 2\n",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("metrics output missing %q", expected)
		}
	}
	metrics.SetNoticeStats(-1, -1, -time.Second, time.Now())
	recorder = httptest.NewRecorder()
	metrics.Handler(recorder, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body = recorder.Body.String()
	if !strings.Contains(body, "open_ads_ssp_notice_outbox_pending 0\n") ||
		!strings.Contains(body, "open_ads_ssp_notice_outbox_oldest_pending_seconds 0.000\n") ||
		!strings.Contains(body, "open_ads_ssp_notice_outbox_failed 0\n") {
		t.Fatal("negative notice outbox gauges were not clamped to zero")
	}
}

func TestCircuitSkipIsNotAnotherTimeout(t *testing.T) {
	m := &Metrics{}
	m.ObserveDSPCall("timeout")
	m.ObserveDSPCall("circuit_open")
	w := httptest.NewRecorder()
	m.Handler(w, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	for _, want := range []string{"dsp_circuit_open_skips_total 1\n", "dsp_timeouts_total 1\n", "dsp_calls_total 2\n"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}
