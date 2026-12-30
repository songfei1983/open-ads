//go:build draftlive && inventorylive && consentlive && qualitylive

package control

import (
	"encoding/hex"
	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/schain"
	"github.com/songfei1983/open-ads/ssp/synthetic"
	"testing"
)

const brandChain = `{"schain":{"ver":"1.0","complete":1,"nodes":[{"asi":"a.test","sid":"one","hp":1},{"asi":"b.test","sid":"two","hp":0}]}}`

func TestPaidBrand(t *testing.T) {
	var cases [2]paidCase
	var retire [2]func() bool
	type observation struct {
		frame    identity.BrandFrame
		rollback func() bool
	}
	var observed [2]chan observation
	p, pair, flows, _, _ := paidPairWith(t, brandChain, func(i int, p *workerProbe, plan DeliveryPlan, r *synthetic.Route) {
		observed[i] = make(chan observation, 2)
		foreign := *r
		foreign.Publisher = "ffffffffffffffffffffffffffffffff"
		if synthetic.ObserveBrand(t.Context(), p.supply, &foreign, plan.Advertiser, func(identity.BrandFrame, func() bool) {}) == nil {
			t.Fatal("foreign publisher")
		}
		err := synthetic.ObserveBrand(t.Context(), p.supply, r, plan.Advertiser, func(f identity.BrandFrame, rollback func() bool) { observed[i] <- observation{f, rollback} })
		if err != nil {
			t.Fatal(err)
		}
		r.Observe("0123456789abcdef0123456789abcdef", schain.Report{})
		if len(observed[i]) != 0 {
			t.Fatal("missing chain accepted")
		}
	})
	t.Run("provision", func(t *testing.T) { verifyProvisionFailures(t, p, pair[0].d.plan, flows[0]) })
	for i, c := range pair {
		if len(observed[i]) != 1 {
			t.Fatal("expected one trusted observation")
		}
		o := <-observed[i]
		retire[i] = o.rollback
		f := o.frame
		plan := c.d.plan
		if f.Tenant != plan.Tenant || f.Advertiser != plan.Advertiser || f.Outcome != "review" || f.Supply != 1 || f.Classification != 2 || f.Policy != 3 {
			t.Fatal("snapshot mismatch")
		}
		event := paidEvent(t, p, plan, flows[i].winner, f)
		if event == ([16]byte{}) {
			t.Fatal("missing source")
		}
		receipt := paidReceipt(t, plan, f)
		if receipt != f.Digest() {
			t.Fatal("receipt mismatch")
		}
		cases[i] = paidCase{plan: plan, event: event, frame: f, bid: flows[i].winner, receipt: receipt}
	}
	reviewPaid(t, p, flows, cases, retire)
}

func paidEvent(t *testing.T, p *workerProbe, plan DeliveryPlan, bid string, f identity.BrandFrame) [16]byte {
	t.Helper()
	var raw []byte
	var count int
	err := p.supply.QueryRowContext(t.Context(), `SELECT COUNT(*),MIN(e.event_id) FROM ssp_delivery_event e
 JOIN publisher_payable_ledger l ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id
 JOIN ssp_billable_outbox o ON o.tenant_id=e.tenant_id AND o.event_id=e.event_id
 WHERE e.tenant_id=? AND BINARY e.auction_id=? AND BINARY e.bid_id=? AND BINARY e.imp_id='1' AND e.event_type='impression'
 AND e.property_id=? AND e.publisher_id=? AND e.placement_id=? AND e.creative_id=? AND e.dsp_id=?
 AND l.entry_type='billable' AND l.amount_micros=60 AND l.currency='USD' AND o.amount_micros=60 AND o.status='delivered'`,
		plan.Tenant[:], hex.EncodeToString(f.Auction[:]), bid, f.Property[:], plan.Publisher[:], plan.Placement[:], plan.Asset[:], plan.Seat[:]).Scan(&count, &raw)
	if err != nil || count != 1 || len(raw) != 16 {
		t.Fatalf("matched %d source rows: %v", count, err)
	}
	return [16]byte(raw)
}
