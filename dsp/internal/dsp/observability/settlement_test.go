package observability

import (
	"strings"
	"testing"
	"time"
)

func TestSettlementStages(t *testing.T) {
	var metrics SettlementMetrics
	trace := metrics.Start(false)
	trace.last = trace.last.Add(-time.Second)
	trace.Mark(Queue)
	bill := metrics.Start(true)
	bill.Mark(Commit)
	var out strings.Builder
	metrics.write(&out)
	for _, want := range []string{
		`open_ads_dsp_settlement_slow_total{outcome="loss",stage="queue"} 1`,
		`open_ads_dsp_settlement_duration_seconds_count{outcome="billable",stage="queue"} 0`,
		`open_ads_dsp_settlement_duration_seconds_count{outcome="billable",stage="commit"} 1`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(out.String(), "\n") != 2*int(stageCount)*3 {
		t.Fatal("unexpected stage cardinality")
	}
}
