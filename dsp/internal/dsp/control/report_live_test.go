//go:build draftlive && inventorylive

package control

import (
	"fmt"
	"testing"
	"time"
)

// Only signed inventory and spend. No order is eligible without a separate
// attribution grant. The second tenant deliberately has no click.
func TestReportSource(t *testing.T) {
	reportSources(t, false)
}
func reportSources(t *testing.T, both bool) (*workerProbe, [2]deliveryCase) {
	t.Helper()
	p, pair, _ := reportFlows(t, both)
	return p, pair
}
func reportFlows(t *testing.T, both bool) (*workerProbe, [2]deliveryCase, [2]func()) {
	return reportAt(t, both, time.Time{})
}
func reportAt(t *testing.T, both bool, start time.Time) (*workerProbe, [2]deliveryCase, [2]func()) {
	var late [2]func()
	p, pair := preparedPair(t)
	writer := p.supply
	if !start.IsZero() {
		writer = draftClockDB(t, "RBAC_SUPPLY_ADDR", "ssp_db", start.Add(time.Second))
	}
	for i, c := range pair {
		plan := c.d.plan
		plan.Win, plan.CPM, plan.Limit = true, 1000000, 10000
		d, err := NewSyntheticDelivery(c.d.w, plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Approve(t.Context(), c.media, c.actor, c.review, plan); err != nil {
			t.Fatal(err)
		}
		c.d = d
		pair[i] = c
		f := c.openMediaOn(t, p, writer)
		for n := range 2 {
			late[i] = reportAuction(t, f, c, n, (both || i == 0) && n == 0, start)
		}
		var count, cost int
		if err := p.demand.QueryRowContext(t.Context(), "SELECT COUNT(*),SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=? AND campaign_id=? AND currency='USD'", plan.Tenant[:], plan.Campaign[:]).Scan(&count, &cost); err != nil || count != 2 || cost != 2000 {
			t.Fatalf("charges %d cost %d err %v", count, cost, err)
		}
	}
	return p, pair, late
}

func reportAuction(t *testing.T, f *mediaFlow, c deliveryCase, n int, click bool, start time.Time) func() {
	t.Helper()
	plan := c.d.plan
	body := fmt.Sprintf(`{"id":"report-%d","imp":[{"id":"1","tagid":"%s","banner":{"w":8,"h":2}}],"site":{"domain":"example.test"}}`, n, deliveryID(plan.Placement))
	var result winningResponse
	f.report(t, c.media, "/openrtb2/auction", body, 200, &result)
	if len(result.SeatBid) != 1 || len(result.SeatBid[0].Bid) != 1 {
		t.Fatal("missing bid")
	}
	bid := result.SeatBid[0].Bid[0]
	select {
	case <-f.incoming:
	case <-time.After(time.Second):
		t.Fatal("missing win")
	}
	select {
	case <-f.done:
	case <-time.After(time.Second):
		t.Fatal("win not completed")
	}
	if start.IsZero() {
		f.impression(t, c.media, bid.Ext.Openads.Token, 202)
	} else {
		f.report(t, c.media, "/internal/v1/supply/impressions", fmt.Sprintf(`{"event_token":%q,"occurred_at":%q}`, bid.Ext.Openads.Token, start.Format(time.RFC3339)), 202, nil)
	}
	if count, err := f.drain(); err != nil || count != 1 {
		t.Fatalf("charge %d %v", count, err)
	}
	follow := func() {
		path := f.visit(t, c.media, framePath(t, bid.Adm), 200)
		ref := f.visit(t, c.media, path, 302)
		if ref == "" || f.visit(t, c.media, path, 302) != ref {
			t.Fatal("unstable click")
		}
	}
	if click {
		follow()
	}
	return follow
}
