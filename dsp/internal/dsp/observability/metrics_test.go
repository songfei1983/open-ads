package observability

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDecisionMetricsUseFixedOutcomeNames(t *testing.T) {
	metrics := &Metrics{}
	metrics.ObserveDecision(true, true, context.DeadlineExceeded, 12*time.Millisecond)
	metrics.ObserveSnapshotLoad(true, 500*time.Millisecond)
	metrics.ObserveSnapshotLoad(false, 0)
	metrics.ObserveBudgetAvailability(time.Millisecond, nil)
	metrics.ObserveBudgetReservation(26*time.Millisecond, os.ErrDeadlineExceeded)

	response := httptest.NewRecorder()
	metrics.Handler(response, httptest.NewRequest("GET", "/metrics", nil))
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
