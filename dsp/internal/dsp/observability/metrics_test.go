package observability

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDecisionClassifiesSocketDeadlinesWithoutHidingErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		timeouts string
	}{
		{"context", context.DeadlineExceeded, "1"},
		{"socket", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "1"},
		{"unknown", errors.New("store unavailable"), "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metrics := &Metrics{}
			metrics.ObserveDecision(true, true, tc.err, time.Millisecond)
			response := httptest.NewRecorder()
			metrics.Handler(response, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
			body := response.Body.String()
			if !strings.Contains(body, "open_ads_dsp_decision_errors_total 1\n") || !strings.Contains(body, "open_ads_dsp_decision_timeouts_total "+tc.timeouts+"\n") {
				t.Fatal("decision error classification lost")
			}
		})
	}
}

func TestDatabaseMetricsExposeOnlyPoolCounts(t *testing.T) {
	metrics := &Metrics{}
	metrics.SetDatabaseStats(func() sql.DBStats {
		return sql.DBStats{MaxOpenConnections: 16, OpenConnections: 16, InUse: 15, Idle: 1,
			WaitCount: 7, WaitDuration: 250 * time.Millisecond, MaxLifetimeClosed: 3}
	})
	response := httptest.NewRecorder()
	metrics.Handler(response, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	for _, want := range []string{
		"open_ads_dsp_db_in_use_connections 15", "open_ads_dsp_db_waits_total 7",
		"open_ads_dsp_db_wait_seconds_total 0.250000000", "open_ads_dsp_db_lifetime_closed_total 3",
	} {
		if !strings.Contains(response.Body.String(), want) {
			t.Errorf("missing database pool metric %q", want)
		}
	}
	metrics.SetDatabaseStats(nil)
	response = httptest.NewRecorder()
	metrics.Handler(response, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	if strings.Contains(response.Body.String(), "open_ads_dsp_db_") {
		t.Fatal("disabled reader still emitted database pool metrics")
	}
}

func TestDecisionMetricsUseFixedOutcomeNames(t *testing.T) {
	metrics := &Metrics{}
	metrics.ObserveDecision(true, true, context.DeadlineExceeded, 12*time.Millisecond)
	metrics.ObserveSnapshotLoad(true, 500*time.Millisecond)
	metrics.ObserveSnapshotLoad(false, 0)
	metrics.ObserveBudgetAvailability(time.Millisecond, nil)
	metrics.ObserveBudgetReservation(26*time.Millisecond, os.ErrDeadlineExceeded)

	response := httptest.NewRecorder()
	metrics.Handler(response, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body := response.Body.String()
	for _, want := range []string{
		"open_ads_dsp_decision_candidates_total 1",
		"open_ads_dsp_decision_no_bids_total 1",
		"open_ads_dsp_decision_errors_total 1",
		"open_ads_dsp_decision_timeouts_total 1",
		"open_ads_dsp_decision_duration_seconds_count 1",
		"open_ads_dsp_snapshot_loads_total 1",
		"open_ads_dsp_snapshot_load_errors_total 1",
		"open_ads_dsp_snapshot_staleness_seconds 0.500000000",
		`open_ads_dsp_budget_duration_seconds_bucket{operation="availability",le="0.001"} 1`,
		`open_ads_dsp_budget_duration_seconds_sum{operation="reserve"} 0.026000000`,
		`open_ads_dsp_budget_duration_seconds_bucket{operation="reserve",le="0.025"} 0`,
		`open_ads_dsp_budget_failures_total{operation="reserve"} 1`,
		`open_ads_dsp_budget_timeouts_total{operation="reserve"} 1`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics response missing %q", want)
		}
	}
	if strings.Contains(body, "request_id") {
		t.Fatal("decision metrics must not expose request identifiers")
	}
}

func TestDecisionCancellationIsNotATimeout(t *testing.T) {
	m := &Metrics{}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, errors.New("storage")} {
		m.ObserveDecision(false, true, err, time.Millisecond)
	}
	w := httptest.NewRecorder()
	m.Handler(w, nil)
	for _, metric := range []string{"errors_total 3", "canceled_total 1", "timeouts_total 1", "other_errors_total 1"} {
		if !strings.Contains(w.Body.String(), "open_ads_dsp_decision_"+metric+"\n") {
			t.Errorf("missing %s", metric)
		}
	}
}

func TestValkeyStageMetrics(t *testing.T) {
	m := &Metrics{}
	m.ObserveValkeyStage("read", 25*time.Millisecond, os.ErrDeadlineExceeded)
	m.ObserveValkeyStage("write", time.Millisecond, nil)
	m.ObserveValkeyStage("unknown", time.Millisecond, nil)
	w := httptest.NewRecorder()
	m.Handler(w, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	for _, want := range []string{
		`open_ads_dsp_valkey_duration_seconds_sum{stage="read"} 0.025000000`,
		`open_ads_dsp_valkey_timeouts_total{stage="read"} 1`,
		`open_ads_dsp_valkey_failures_total{stage="write"} 0`,
		`open_ads_dsp_valkey_duration_seconds_count{stage="connect"} 0`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(w.Body.String(), `stage="unknown"`) {
		t.Error("unexpected stage label")
	}
}
