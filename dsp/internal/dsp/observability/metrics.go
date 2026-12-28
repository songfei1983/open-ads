package observability

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"sync/atomic"
	"time"
)

var metricBuckets = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25}

var budgetBuckets = [...]time.Duration{time.Millisecond, 5 * time.Millisecond, 10 * time.Millisecond, 25 * time.Millisecond}

type budgetOperation struct {
	nanos, failures, timeouts atomic.Uint64
	buckets                   [len(budgetBuckets) + 1]atomic.Uint64
}

func (m *budgetOperation) observe(duration time.Duration, err error) {
	m.nanos.Add(uint64(duration))
	if err != nil {
		m.failures.Add(1)
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
			m.timeouts.Add(1)
		}
	}
	for i, bound := range budgetBuckets {
		if duration <= bound {
			m.buckets[i].Add(1)
			return
		}
	}
	m.buckets[len(budgetBuckets)].Add(1)
}

func (m *budgetOperation) write(w http.ResponseWriter, operation string) {
	m.writeSeries(w, "budget", "operation", operation)
}
func (m *budgetOperation) writeSeries(w http.ResponseWriter, family, label, operation string) {
	var count uint64
	for i, bound := range budgetBuckets {
		count += m.buckets[i].Load()
		writeMetric(w, "open_ads_dsp_%s_duration_seconds_bucket{%s=%q,le=\"%.3f\"} %d\n", family, label, operation, bound.Seconds(), count)
	}
	count += m.buckets[len(budgetBuckets)].Load()
	writeMetric(w, "open_ads_dsp_%s_duration_seconds_bucket{%s=%q,le=\"+Inf\"} %d\n", family, label, operation, count)
	writeMetric(w, "open_ads_dsp_%s_duration_seconds_sum{%s=%q} %.9f\n", family, label, operation, float64(m.nanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_dsp_%s_duration_seconds_count{%s=%q} %d\n", family, label, operation, count)
	writeMetric(w, "open_ads_dsp_%s_failures_total{%s=%q} %d\n", family, label, operation, m.failures.Load())
	writeMetric(w, "open_ads_dsp_%s_timeouts_total{%s=%q} %d\n", family, label, operation, m.timeouts.Load())
}

var valkeyStages = [...]string{"wait", "connect", "write", "read"}

// ObserveValkeyStage measures caller time for pool misses and command I/O.
func (m *Metrics) ObserveValkeyStage(stage string, duration time.Duration, err error) {
	for i, name := range valkeyStages {
		if name == stage {
			m.valkey[i].observe(duration, err)
			return
		}
	}
}

// Metrics contains low-cardinality HTTP service metrics.
type Metrics struct {
	valkey                 [len(valkeyStages)]budgetOperation
	Settlements            SettlementMetrics
	Shadow                 ShadowMetrics
	databaseStats          atomic.Pointer[func() sql.DBStats]
	requests               atomic.Uint64
	errors                 atomic.Uint64
	durationNanos          atomic.Uint64
	buckets                [len(metricBuckets) + 1]atomic.Uint64
	decisionCandidates     atomic.Uint64
	decisionNoBids         atomic.Uint64
	decisionErrors         atomic.Uint64
	decisionCanceled       atomic.Uint64
	decisionOtherErrors    atomic.Uint64
	decisionTimeouts       atomic.Uint64
	decisionDurationNanos  atomic.Uint64
	decisionCount          atomic.Uint64
	budgetAvailable        budgetOperation
	budgetReserve          budgetOperation
	budgetLoss             budgetOperation
	snapshotLoadsTotal     atomic.Uint64
	snapshotLoadErrors     atomic.Uint64
	snapshotStalenessNanos atomic.Uint64
	// snapshotLoadDurationNanos records total nanoseconds spent loading snapshots.
	// Exported as open_ads_dsp_snapshot_load_duration_seconds_sum and count.
	snapshotLoadDurationNanos atomic.Uint64
}

// SetDatabaseStats installs a safe pool snapshot reader without exposing a DSN.
func (m *Metrics) SetDatabaseStats(read func() sql.DBStats) {
	if read == nil {
		m.databaseStats.Store(nil)
		return
	}
	m.databaseStats.Store(&read)
}

// ObserveLossSettlement includes time in the lease queue and durable store.
func (m *Metrics) ObserveLossSettlement(duration time.Duration, err error) {
	m.budgetLoss.observe(duration, err)
}

// ObserveBudgetAvailability measures a Valkey balance lookup.
func (m *Metrics) ObserveBudgetAvailability(duration time.Duration, err error) {
	m.budgetAvailable.observe(duration, err)
}

// ObserveBudgetReservation measures an atomic Valkey budget reservation.
func (m *Metrics) ObserveBudgetReservation(duration time.Duration, err error) {
	m.budgetReserve.observe(duration, err)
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

// ObserveDecision records fixed-cardinality decision outcomes without request
// identifiers or other caller-controlled labels.
func (m *Metrics) ObserveDecision(candidate, noBid bool, err error, duration time.Duration) {
	if candidate {
		m.decisionCandidates.Add(1)
	}
	if noBid {
		m.decisionNoBids.Add(1)
	}
	if err != nil {
		m.decisionErrors.Add(1)
		switch {
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded):
			m.decisionTimeouts.Add(1)
		case errors.Is(err, context.Canceled):
			m.decisionCanceled.Add(1)
		default:
			m.decisionOtherErrors.Add(1)
		}
	}
	m.decisionDurationNanos.Add(uint64(duration))
	m.decisionCount.Add(1)
}

// ObserveSnapshotLoad records a snapshot synchronization outcome and its staleness.
func (m *Metrics) ObserveSnapshotLoad(success bool, staleness time.Duration) {
	if success {
		m.snapshotLoadsTotal.Add(1)
		m.snapshotStalenessNanos.Store(uint64(staleness))
	} else {
		m.snapshotLoadErrors.Add(1)
	}
}

// ObserveSnapshotLoadDuration records the time taken for a snapshot load operation.
func (m *Metrics) ObserveSnapshotLoadDuration(d time.Duration) {
	m.snapshotLoadDurationNanos.Add(uint64(d))
}

// SetSnapshotStaleness updates the snapshot staleness duration.
func (m *Metrics) SetSnapshotStaleness(staleness time.Duration) {
	m.snapshotStalenessNanos.Store(uint64(staleness))
}

// Handler exposes metrics in Prometheus text format.
func (m *Metrics) Handler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	m.Shadow.write(w)
	if read := m.databaseStats.Load(); read != nil {
		stats := (*read)()
		writeMetric(w, "open_ads_dsp_db_max_open_connections %d\n", stats.MaxOpenConnections)
		writeMetric(w, "open_ads_dsp_db_open_connections %d\n", stats.OpenConnections)
		writeMetric(w, "open_ads_dsp_db_in_use_connections %d\n", stats.InUse)
		writeMetric(w, "open_ads_dsp_db_idle_connections %d\n", stats.Idle)
		writeMetric(w, "open_ads_dsp_db_waits_total %d\n", stats.WaitCount)
		writeMetric(w, "open_ads_dsp_db_wait_seconds_total %.9f\n", stats.WaitDuration.Seconds())
		writeMetric(w, "open_ads_dsp_db_max_idle_closed_total %d\n", stats.MaxIdleClosed)
		writeMetric(w, "open_ads_dsp_db_idle_time_closed_total %d\n", stats.MaxIdleTimeClosed)
		writeMetric(w, "open_ads_dsp_db_lifetime_closed_total %d\n", stats.MaxLifetimeClosed)
	}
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
	requests := m.requests.Load()
	writeMetric(w, "open_ads_http_requests_total %d\n", requests)
	writeMetric(w, "open_ads_http_errors_total %d\n", m.errors.Load())
	writeMetric(w, "open_ads_http_request_duration_seconds_sum %.9f\n", float64(m.durationNanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_http_request_duration_seconds_count %d\n", requests)
	writeMetric(w, "open_ads_dsp_decision_candidates_total %d\n", m.decisionCandidates.Load())
	writeMetric(w, "open_ads_dsp_decision_no_bids_total %d\n", m.decisionNoBids.Load())
	writeMetric(w, "open_ads_dsp_decision_errors_total %d\n", m.decisionErrors.Load())
	writeMetric(w, "open_ads_dsp_decision_canceled_total %d\n", m.decisionCanceled.Load())
	writeMetric(w, "open_ads_dsp_decision_other_errors_total %d\n", m.decisionOtherErrors.Load())
	writeMetric(w, "open_ads_dsp_decision_timeouts_total %d\n", m.decisionTimeouts.Load())
	writeMetric(w, "open_ads_dsp_decision_duration_seconds_sum %.9f\n", float64(m.decisionDurationNanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_dsp_decision_duration_seconds_count %d\n", m.decisionCount.Load())
	m.writeBudgetMetrics(w)
	m.Settlements.write(w)
	writeMetric(w, "open_ads_dsp_snapshot_loads_total %d\n", m.snapshotLoadsTotal.Load())
	writeMetric(w, "open_ads_dsp_snapshot_load_errors_total %d\n", m.snapshotLoadErrors.Load())
	writeMetric(w, "open_ads_dsp_snapshot_staleness_seconds %.9f\n", float64(m.snapshotStalenessNanos.Load())/float64(time.Second))
	// Snapshot load duration metrics: sum and count (count aligns with total loads).
	writeMetric(w, "open_ads_dsp_snapshot_load_duration_seconds_sum %.9f\n", float64(m.snapshotLoadDurationNanos.Load())/float64(time.Second))
	writeMetric(w, "open_ads_dsp_snapshot_load_duration_seconds_count %d\n", m.snapshotLoadsTotal.Load())

	var cumulative uint64
	for i, bound := range metricBuckets {
		cumulative += m.buckets[i].Load()
		writeMetric(w, "open_ads_http_request_duration_seconds_bucket{le=\"%.3f\"} %d\n", bound, cumulative)
	}
	cumulative += m.buckets[len(metricBuckets)].Load()
	writeMetric(w, "open_ads_http_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
}

func writeMetric(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		slog.Debug("write DSP metric", "error", err)
	}
}

func (m *Metrics) writeBudgetMetrics(w http.ResponseWriter) {
	m.budgetAvailable.write(w, "availability")
	m.budgetReserve.write(w, "reserve")
	m.budgetLoss.write(w, "loss_settlement")
	for i, stage := range valkeyStages {
		m.valkey[i].writeSeries(w, "valkey", "stage", stage)
	}
}
