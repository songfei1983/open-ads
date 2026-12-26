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

func writeMetric(w io.Writer, format string, args ...any) {
	if _, err := fmt.Fprintf(w, format, args...); err != nil {
		slog.Debug("write DMP metric", "error", err)
	}
}

var metricBuckets = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25}

// Metrics contains low-cardinality HTTP service metrics.
type Metrics struct {
	requests      atomic.Uint64
	errors        atomic.Uint64
	durationNanos atomic.Uint64
	buckets       [len(metricBuckets) + 1]atomic.Uint64
	business      *Business
}

// SetBusiness makes the handler render a caller-owned business registry.
func (m *Metrics) SetBusiness(business *Business) {
	if business != nil {
		m.business = business
	}
}

// Business returns the business metric set rendered with the HTTP metrics.
func (m *Metrics) Business() *Business {
	if m.business == nil {
		m.business = NewBusiness()
	}
	return m.business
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

// Handler exposes metrics in Prometheus text format.
func (m *Metrics) Handler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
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

	var cumulative uint64
	for i, bound := range metricBuckets {
		cumulative += m.buckets[i].Load()
		writeMetric(w, "open_ads_http_request_duration_seconds_bucket{le=\"%.3f\"} %d\n", bound, cumulative)
	}
	cumulative += m.buckets[len(metricBuckets)].Load()
	writeMetric(w, "open_ads_http_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", cumulative)
	if business := m.Business(); business != nil {
		business.Write(w)
	}
}
