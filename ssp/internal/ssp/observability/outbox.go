package observability

import (
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// OutboxStage tracks elapsed work, including failures. Concurrent callbacks
// overlap, so the cumulative duration is not wall-clock drain time.
type OutboxStage struct {
	calls, failures, nanos atomic.Uint64
}

func (s *OutboxStage) Observe(start time.Time, ok bool) {
	s.nanos.Add(uint64(time.Since(start)))
	s.calls.Add(1)
	if !ok {
		s.failures.Add(1)
	}
}

func (s *OutboxStage) write(w io.Writer, name string) {
	fmt.Fprintf(w, "open_ads_ssp_outbox_calls_total{stage=%q} %d\n", name, s.calls.Load())
	fmt.Fprintf(w, "open_ads_ssp_outbox_failures_total{stage=%q} %d\n", name, s.failures.Load())
	fmt.Fprintf(w, "open_ads_ssp_outbox_duration_seconds_sum{stage=%q} %.9f\n", name, float64(s.nanos.Load())/float64(time.Second))
}
