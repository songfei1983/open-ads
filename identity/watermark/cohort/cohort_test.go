//go:build projectionlive && financeprojection

package cohort

import (
	"github.com/songfei1983/open-ads/identity/watermark"
	"testing"
	"time"
)

func TestScope(t *testing.T) {
	id := [16]byte{1}
	m := Manifest{Tenant: id, Publisher: id, Placement: id, Seat: id, Creative: id, Advertiser: id, Campaign: id, Line: id, Start: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Batch: [32]byte{1}}
	m.Click = m.Start
	badTime := m
	badTime.Click = m.Start.Add(Duration)
	if badTime.accepts(m.Pin(3, 2)) {
		t.Fatal("click outside sealed window")
	}
	pin := m.Pin(3, 2)
	if !m.accepts(pin) {
		t.Fatal("valid pin")
	}
	for _, mutate := range []func(*watermark.Pair){
		func(p *watermark.Pair) { p.Supply.Tenant = "other" },
		func(p *watermark.Pair) { p.Demand.Start = p.Demand.Start.Add(time.Second) },
		func(p *watermark.Pair) { p.Demand.Tail++ },
		func(p *watermark.Pair) { p.Supply.Source = "dsp" },
		func(p *watermark.Pair) { p.Demand.Revision = 1 },
	} {
		bad := pin
		mutate(&bad)
		if m.accepts(bad) {
			t.Fatal("untrusted pin")
		}
	}
	other := m
	other.Campaign[0]++
	if m.Binding() == other.Binding() {
		t.Fatal("campaign alias")
	}
}
