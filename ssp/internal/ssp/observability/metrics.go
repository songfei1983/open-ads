package observability

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime"
	"sync/atomic"
	"time"
)

var metricBuckets = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25}

// auctionBuckets cover the full request budget plus a deliberate over-budget
// tail so p95/p99 can be observed without relying on the all-routes HTTP metric.
var auctionBuckets = [...]float64{0.01, 0.025, 0.05, 0.075, 0.1, 0.15, 0.2, 0.25, 0.5}

// Metrics contains low-cardinality SSP metrics. Labels are fixed so a hostile
// request cannot create unbounded series.
type Metrics struct {
	OutboxClaim, OutboxCallback, OutboxAck OutboxStage
	Views                                  Views
	impressions                            [2][4]atomic.Uint64
	clicks, duplicateClicks, failedClicks  atomic.Uint64
	requests                               atomic.Uint64
	errors                                 atomic.Uint64
	audienceCalls                          atomic.Uint64
	durationNanos                          atomic.Uint64
	buckets                                [len(metricBuckets) + 1]atomic.Uint64

	auctions             atomic.Uint64
	filled               atomic.Uint64
	noFill               atomic.Uint64
	dspCalls             atomic.Uint64
	dspErrors            atomic.Uint64
	dspTimeouts          atomic.Uint64
	dspCircuitOpen       atomic.Uint64
	dspQPSLimited        atomic.Uint64
	invalidResponse      atomic.Uint64
	belowFloor           atomic.Uint64
	currencyMismatch     atomic.Uint64
	creativeRejected     atomic.Uint64
	deadlineExpired      atomic.Uint64
	noticesSent          atomic.Uint64
	noticeRetries        atomic.Uint64
	noticesFailed        atomic.Uint64
	noticeStats          atomic.Pointer[noticeSnapshot]
	noticeStatsErrors    atomic.Uint64
	rendersServed        atomic.Uint64
	rendersFailed        atomic.Uint64
	assetsTampered       atomic.Uint64
	snapshotLoads        atomic.Uint64
	snapshotErrors       atomic.Uint64
	configSyncs          atomic.Uint64
	snapshotStaleMS      atomic.Int64
	loadDurationNanos    atomic.Uint64
	auctionDurationNanos atomic.Uint64
	auctionBuckets       [len(auctionBuckets) + 1]atomic.Uint64
}

// Observe records one completed HTTP request.
func (m *Metrics) Observe(status int, duration time.Duration) {
	m.requests.Add(1)
	if status >= http.StatusInternalServerError {
		m.errors.Add(1)
	}
	m.durationNanos.Add(uint64(duration))
	seconds := duration.Seconds()
	for i, bound := range metricBuckets {
		if seconds <= bound {
			m.buckets[i].Add(1)
			return
		}
	}
	m.buckets[len(metricBuckets)].Add(1)
}

// ObserveAuctionDuration records the end-to-end auction engine latency. It is
// independent of the all-route HTTP histogram so SLA queries can exclude admin
// and render traffic.
func (m *Metrics) ObserveAuctionDuration(duration time.Duration) {
	if duration < 0 {
		duration = 0
	}
	m.auctionDurationNanos.Add(uint64(duration))
	seconds := duration.Seconds()
	for i, bound := range auctionBuckets {
		if seconds <= bound {
			m.auctionBuckets[i].Add(1)
			return
		}
	}
	m.auctionBuckets[len(auctionBuckets)].Add(1)
}

// ObserveAudienceResolve records one DMP audience resolution call.
func (m *Metrics) ObserveAudienceResolve() { m.audienceCalls.Add(1) }

// ObserveAuction records one auction outcome.
func (m *Metrics) ObserveAuction(outcome string) {
	m.auctions.Add(1)
	switch outcome {
	case "filled":
		m.filled.Add(1)
	case "no_fill":
		m.noFill.Add(1)
	}
}

// ObserveDSPCall records one bidder call outcome.
func (m *Metrics) ObserveDSPCall(outcome string) {
	m.dspCalls.Add(1)
	switch outcome {
	case "error":
		m.dspErrors.Add(1)
	case "timeout":
		m.dspTimeouts.Add(1)
	case "circuit_open":
		m.dspCircuitOpen.Add(1)
	}
}

// ObserveDSPQPSLimited records a bidder skipped by its per-endpoint QPS quota.
// It is deliberately not part of dsp_calls_total, so throttling a noisy bidder
// does not change the denominator of the DSP timeout-rate objective.
func (m *Metrics) ObserveDSPQPSLimited() {
	m.dspQPSLimited.Add(1)
}

// ObserveBidRejected records why a bid was refused.
func (m *Metrics) ObserveBidRejected(reason string) {
	switch reason {
	case "below_floor":
		m.belowFloor.Add(1)
	case "currency_mismatch":
		m.currencyMismatch.Add(1)
	case "creative_not_whitelisted":
		m.creativeRejected.Add(1)
	case "deadline_expired":
		m.deadlineExpired.Add(1)
	case "invalid_response":
		m.invalidResponse.Add(1)
	}
}

// ObserveNoticeRetry counts additional attempts independently of final delivery.
func (m *Metrics) ObserveNoticeRetry() { m.noticeRetries.Add(1) }

// ObserveNotice records win/loss notice delivery.
func (m *Metrics) ObserveNotice(ok bool) {
	if ok {
		m.noticesSent.Add(1)
		return
	}
	m.noticesFailed.Add(1)
}

type noticeSnapshot struct {
	pending, failed int64
	oldest          time.Duration
	started         time.Time
}

// SetNoticeStats publishes one coherent sample, aged from query start.
func (m *Metrics) SetNoticeStats(pending, failed int64, oldest time.Duration, started time.Time) {
	m.noticeStats.Store(&noticeSnapshot{max(0, pending), max(0, failed), max(0, oldest), started})
}

func (m *Metrics) ObserveNoticeStatsError() { m.noticeStatsErrors.Add(1) }

func (m *Metrics) writeNoticeStats(w io.Writer) {
	sample := m.noticeStats.Load()
	age := -1.0
	if sample == nil {
		sample = &noticeSnapshot{}
	} else {
		age = time.Since(sample.started).Seconds()
	}
	writeMetric(w, "open_ads_ssp_notice_outbox_stats_age_seconds %.3f\n", age)
	writeMetric(w, "open_ads_ssp_notice_outbox_stats_errors_total %d\n", m.noticeStatsErrors.Load())
	writeMetric(w, "open_ads_ssp_notice_outbox_pending %d\n", sample.pending)
	writeMetric(w, "open_ads_ssp_notice_outbox_oldest_pending_seconds %.3f\n", sample.oldest.Seconds())
	writeMetric(w, "open_ads_ssp_notice_outbox_failed %d\n", sample.failed)
}

// ObserveImpression only exports fixed labels. Storage failures are not invalid traffic.
func (m *Metrics) ObserveImpression(supply bool, status int) {
	if m == nil {
		return
	}
	source := 0
	if supply {
		source = 1
	}
	outcome := 3
	switch status {
	case http.StatusAccepted:
		outcome = 0
	case http.StatusOK:
		outcome = 1
	case http.StatusBadRequest:
		outcome = 2
	}
	m.impressions[source][outcome].Add(1)
}

// ObserveClick counts measurement outcomes independently from billable events.
func (m *Metrics) ObserveClick(replay bool, err error) {
	switch {
	case err != nil:
		m.failedClicks.Add(1)
	case replay:
		m.duplicateClicks.Add(1)
	default:
		m.clicks.Add(1)
	}
}

// ObserveRender records renderer outcomes.
func (m *Metrics) ObserveRender(outcome string) {
	switch outcome {
	case "served":
		m.rendersServed.Add(1)
	case "tampered":
		m.assetsTampered.Add(1)
	default:
		m.rendersFailed.Add(1)
	}
}

// ObserveSnapshotLoad records one config refresh attempt.
func (m *Metrics) ObserveSnapshotLoad(ok bool, staleness time.Duration) {
	if ok {
		m.snapshotLoads.Add(1)
		m.configSyncs.Add(1)
		if staleness < 0 {
			staleness = 0
		}
		m.snapshotStaleMS.Store(staleness.Milliseconds())
		return
	}
	m.snapshotErrors.Add(1)
}

// ObserveSnapshotLoadDuration records one manifest load duration.
func (m *Metrics) ObserveSnapshotLoadDuration(duration time.Duration) {
	if duration > 0 {
		m.loadDurationNanos.Add(uint64(duration))
	}
}

// SetSnapshotStaleness reports how long the instance has been out of sync.
func (m *Metrics) SetSnapshotStaleness(staleness time.Duration) {
	if staleness < 0 {
		staleness = 0
	}
	m.snapshotStaleMS.Store(staleness.Milliseconds())
}

// Handler exposes metrics in Prometheus text format.
func (m *Metrics) Handler(w http.ResponseWriter, _ *http.Request) {
	m.OutboxClaim.write(w, "claim")
	m.OutboxCallback.write(w, "callback")
	m.OutboxAck.write(w, "ack")
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	m.Views.write(w)
	writeRuntimeMetrics(w)
	requests := m.requests.Load()
	writeMetric(w, "open_ads_http_requests_total %d\n", requests)
	writeMetric(w, "open_ads_http_errors_total %d\n", m.errors.Load())
	writeMetric(w, "open_ads_audience_resolves_total %d\n", m.audienceCalls.Load())
	writeMetric(w, "open_ads_ssp_auctions_total %d\n", m.auctions.Load())
	writeMetric(w, "open_ads_ssp_auctions_filled_total %d\n", m.filled.Load())
	writeMetric(w, "open_ads_ssp_auctions_no_fill_total %d\n", m.noFill.Load())
	writeMetric(w, "open_ads_ssp_auction_duration_seconds_sum %.9f\n", float64(m.auctionDurationNanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_ssp_auction_duration_seconds_count %d\n", m.auctions.Load())
	var auctionCumulative uint64
	for i, bound := range auctionBuckets {
		auctionCumulative += m.auctionBuckets[i].Load()
		writeMetric(w, "open_ads_ssp_auction_duration_seconds_bucket{le=\"%.3f\"} %d\n", bound, auctionCumulative)
	}
	auctionCumulative += m.auctionBuckets[len(auctionBuckets)].Load()
	writeMetric(w, "open_ads_ssp_auction_duration_seconds_bucket{le=\"+Inf\"} %d\n", auctionCumulative)
	m.writeBidMetrics(w)
	for i, source := range []string{"sdk", "supply"} {
		for j, outcome := range []string{"accepted", "duplicate", "rejected", "unavailable"} {
			writeMetric(w, "open_ads_ssp_impression_reports_total{source=%q,outcome=%q} %d\n", source, outcome, m.impressions[i][j].Load())
		}
	}
	writeMetric(w, "open_ads_ssp_clicks_total %d\nopen_ads_ssp_click_duplicates_total %d\nopen_ads_ssp_click_failures_total %d\n", m.clicks.Load(), m.duplicateClicks.Load(), m.failedClicks.Load())
	writeMetric(w, "open_ads_ssp_renders_served_total %d\n", m.rendersServed.Load())
	writeMetric(w, "open_ads_ssp_renders_failed_total %d\n", m.rendersFailed.Load())
	writeMetric(w, "open_ads_ssp_assets_tampered_total %d\n", m.assetsTampered.Load())
	writeMetric(w, "open_ads_ssp_snapshot_loads_total %d\n", m.snapshotLoads.Load())
	writeMetric(w, "open_ads_ssp_snapshot_load_errors_total %d\n", m.snapshotErrors.Load())
	writeMetric(w, "open_ads_ssp_config_syncs_total %d\n", m.configSyncs.Load())
	writeMetric(w, "open_ads_ssp_snapshot_staleness_seconds %.3f\n", float64(m.snapshotStaleMS.Load())/1000)
	writeMetric(w, "open_ads_ssp_snapshot_load_duration_seconds_sum %.9f\n", float64(m.loadDurationNanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_ssp_snapshot_load_duration_seconds_count %d\n", m.snapshotLoads.Load())
	writeMetric(w, "open_ads_http_request_duration_seconds_sum %.9f\n", float64(m.durationNanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_http_request_duration_seconds_count %d\n", requests)

	var cumulative uint64
	for i, bound := range metricBuckets {
		cumulative += m.buckets[i].Load()
		writeMetric(w, "open_ads_http_request_duration_seconds_bucket{le=\"%.3f\"} %d\n", bound, cumulative)
	}
	cumulative += m.buckets[len(metricBuckets)].Load()
	writeMetric(w, "open_ads_http_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
}

func (m *Metrics) writeBidMetrics(w io.Writer) {
	writeMetric(w, "open_ads_ssp_dsp_calls_total %d\n", m.dspCalls.Load())
	writeMetric(w, "open_ads_ssp_dsp_errors_total %d\n", m.dspErrors.Load())
	writeMetric(w, "open_ads_ssp_dsp_timeouts_total %d\n", m.dspTimeouts.Load())
	writeMetric(w, "open_ads_ssp_dsp_circuit_open_skips_total %d\n", m.dspCircuitOpen.Load())
	writeMetric(w, "open_ads_ssp_dsp_qps_limited_total %d\n", m.dspQPSLimited.Load())
	writeMetric(w, "open_ads_ssp_bids_invalid_response_total %d\n", m.invalidResponse.Load())
	writeMetric(w, "open_ads_ssp_bids_below_floor_total %d\n", m.belowFloor.Load())
	writeMetric(w, "open_ads_ssp_bids_currency_mismatch_total %d\n", m.currencyMismatch.Load())
	writeMetric(w, "open_ads_ssp_bids_creative_rejected_total %d\n", m.creativeRejected.Load())
	writeMetric(w, "open_ads_ssp_bids_deadline_expired_total %d\n", m.deadlineExpired.Load())
	writeMetric(w, "open_ads_ssp_notice_retries_total %d\n", m.noticeRetries.Load())
	writeMetric(w, "open_ads_ssp_notices_sent_total %d\n", m.noticesSent.Load())
	writeMetric(w, "open_ads_ssp_notices_failed_total %d\n", m.noticesFailed.Load())
	m.writeNoticeStats(w)

}

func writeRuntimeMetrics(w io.Writer) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	writeMetric(w, "open_ads_go_heap_alloc_bytes %d\n", memory.HeapAlloc)
	writeMetric(w, "open_ads_go_heap_inuse_bytes %d\n", memory.HeapInuse)
	writeMetric(w, "open_ads_go_gc_cycles_total %d\n", memory.NumGC)
	writeMetric(w, "open_ads_go_gc_pause_seconds_total %.9f\n", float64(memory.PauseTotalNs)/float64(time.Second))
	var recentPauseMax uint64
	for _, pause := range memory.PauseNs {
		if pause > recentPauseMax {
			recentPauseMax = pause
		}
	}
	writeMetric(w, "open_ads_go_gc_last_256_pause_max_seconds %.9f\n", float64(recentPauseMax)/float64(time.Second))
	writeMetric(w, "open_ads_go_goroutines %d\n", runtime.NumGoroutine())

}

func writeMetric(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		slog.Debug("write SSP metric", "error", err)
	}
}
