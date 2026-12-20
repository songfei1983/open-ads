package observability

import (
	"fmt"
	"io"
	"sync/atomic"
	"time"
)

// ShadowMetrics is configured once before serving. Never label by request or placement.
type ShadowMetrics struct {
	version                                string
	rejected                               bool
	scored, invalid, cold, nanos, ctr, cvr atomic.Uint64
}

func (m *ShadowMetrics) Enable(version string) { m.version = version }
func (m *ShadowMetrics) Reject()               { m.rejected = true }

func (m *ShadowMetrics) Observe(ctr, cvr float64, ok, cold bool, d time.Duration) {
	if !ok {
		m.invalid.Add(1)
		return
	}
	if cold {
		m.cold.Add(1)
	}
	m.ctr.Add(uint64(ctr*1e9 + 0.5))
	m.cvr.Add(uint64(cvr*1e9 + 0.5))
	m.nanos.Add(uint64(d))
	m.scored.Add(1)
}

func (m *ShadowMetrics) write(w io.Writer) {
	state := "disabled"
	if m.rejected {
		state = "rejected"
	} else if m.version != "" {
		state = "active"
	}
	fmt.Fprintf(w, "open_ads_dsp_shadow_info{state=%q,sha256=%q} 1\n", state, m.version)
	fmt.Fprintf(w, "open_ads_dsp_shadow_scored_total %d\n", m.scored.Load())
	fmt.Fprintf(w, "open_ads_dsp_shadow_invalid_tag_total %d\n", m.invalid.Load())
	fmt.Fprintf(w, "open_ads_dsp_shadow_cold_total %d\n", m.cold.Load())
	fmt.Fprintf(w, "open_ads_dsp_shadow_duration_seconds_total %.9f\n", float64(m.nanos.Load())/1e9)
	fmt.Fprintf(w, "open_ads_dsp_shadow_pctr_total %.9f\n", float64(m.ctr.Load())/1e9)
	fmt.Fprintf(w, "open_ads_dsp_shadow_pcvr_total %.9f\n", float64(m.cvr.Load())/1e9)
}
