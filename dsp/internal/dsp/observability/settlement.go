package observability

import (
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// SettlementStage values are internal only. Never use reservation or tenant IDs as labels.
type SettlementStage int

const (
	Queue SettlementStage = iota
	Connection
	Begin
	Replay
	LeaseLock
	LeaseWrite
	AccountWrite
	Receipt
	Attribution
	Delivery
	Ledger
	Commit
	RuntimePair
	stageCount
)

var stageNames = [stageCount]string{"queue", "connection", "begin", "replay", "lease_lock", "lease_write", "account_write", "receipt", "attribution", "delivery", "ledger", "commit", "runtime_pair"}

type settlementStageStats struct{ calls, nanos, slow atomic.Uint64 }
type SettlementMetrics [2][stageCount]settlementStageStats

// SettlementTrace is local to one settlement goroutine.
type SettlementTrace struct {
	stats *[stageCount]settlementStageStats
	last  time.Time
}

func (m *SettlementMetrics) Start(billable bool) SettlementTrace {
	if m == nil {
		return SettlementTrace{}
	}
	idx := 0
	if billable {
		idx = 1
	}
	return SettlementTrace{&m[idx], time.Now()}
}

// Mark includes failed attempts. Locking statement timings include SQL and transport.
func (t *SettlementTrace) Mark(stage SettlementStage) {
	if t.stats == nil {
		return
	}
	now := time.Now()
	elapsed := now.Sub(t.last)
	t.last = now
	s := &t.stats[stage]
	s.nanos.Add(uint64(elapsed))
	if elapsed >= 25*time.Millisecond {
		s.slow.Add(1)
	}
	s.calls.Add(1)
}

func (m *SettlementMetrics) write(w io.Writer) {
	for i, outcome := range []string{"loss", "billable"} {
		for j, name := range stageNames {
			s := &m[i][j]
			labels := fmt.Sprintf("{outcome=%q,stage=%q}", outcome, name)
			writeMetric(w, "open_ads_dsp_settlement_duration_seconds_count%s %d\n", labels, s.calls.Load())
			writeMetric(w, "open_ads_dsp_settlement_duration_seconds_sum%s %.9f\n", labels, float64(s.nanos.Load())/float64(time.Second))
			writeMetric(w, "open_ads_dsp_settlement_slow_total%s %d\n", labels, s.slow.Load())
		}
	}
}
