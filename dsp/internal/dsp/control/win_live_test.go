//go:build draftlive && inventorylive

package control

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

func paidPair(t *testing.T) (*workerProbe, [2]deliveryCase, [2]*mediaFlow, [2]string, [2]string) {
	return paidPairWith(t, "", nil)
}
func paidPairWith(t *testing.T, source string, observe func(int, *workerProbe, DeliveryPlan, *synthetic.Route)) (*workerProbe, [2]deliveryCase, [2]*mediaFlow, [2]string, [2]string) {
	p, pair := preparedPair(t)
	var flows [2]*mediaFlow
	var events, frames [2]string
	for i, c := range pair {
		plan := c.d.plan
		plan.Win = true
		d, err := NewSyntheticDelivery(c.d.w, plan)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Approve(t.Context(), c.media, c.actor, c.review, plan); err != nil {
			t.Fatal(err)
		}
		c.d = d
		if observe != nil {
			c.observe = func(r *synthetic.Route) { observe(i, p, plan, r) }
		}
		pair[i] = c
		flows[i] = c.openMedia(t, p)
		body := `{"id":"same","imp":[{"id":"1","tagid":"` + deliveryID(plan.Placement) + `","banner":{"w":8,"h":2}}],"site":{"domain":"example.test"}}`
		if source != "" {
			body = strings.TrimSuffix(body, "}") + `,"source":` + source + "}"
		}
		frames[i], events[i] = flows[i].winningBid(t, c.media, body, plan)
	}
	for i, c := range pair {
		f := flows[i]
		f.requireWin(t, p, c.d.plan)
		f.impression(t, c.media, events[1-i], 400)
		f.impression(t, pair[1-i].media, events[i], 401)
		f.impression(t, c.media, events[i], 202)
		f.impression(t, c.media, events[i], 200)
		f.payable(t, p, c.d.plan, "pending")
		f.retryCharge(t, p, c.d.plan)
		if n, err := f.drain(); err != nil || n != 1 {
			t.Fatalf("drain=%d err=%v", n, err)
		}
		f.payable(t, p, c.d.plan, "delivered")
		f.budget(t, p, c.d.plan, "0", 2, "billable", 60)
		checkSpend(t, p, c.d.plan, 1)
	}
	return p, pair, flows, events, frames
}

func TestPublisherWin(t *testing.T) {
	p, pair, flows, events, frames := paidPair(t)
	clicks := verifyLinks(t, p, pair, flows, frames)
	t.Run("provision", func(t *testing.T) { verifyProvisionFailures(t, p, pair[0].d.plan, flows[0]) })
	p.vote(t, true)
	flows[1].inventory(pair[1].media, "GET", "", 503)
	flows[1].visit(t, pair[1].media, clicks[1], 503)
	flows[1].impression(t, pair[1].media, events[1], 503)
	flows[1].payable(t, p, pair[1].d.plan, "delivered")
}

func (f *mediaFlow) impression(t *testing.T, media, event string, want int) {
	t.Helper()
	f.report(t, media, "/internal/v1/supply/impressions", `{"event_token":"`+event+`"}`, want, nil)
}

func (f *mediaFlow) report(t *testing.T, media, path, body string, want int, out any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", f.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+media)
	req.Header.Set("X-Supply-Key", f.key)
	if err := requestauth.SignRequest(req, []byte(body), []byte(f.key), time.Now()); err != nil {
		t.Fatal(err)
	}
	res, err := f.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s got %d want %d", path, res.StatusCode, want)
	}
	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *mediaFlow) payable(t *testing.T, p *workerProbe, plan DeliveryPlan, status string) {
	t.Helper()
	var n, amount int
	err := p.supply.QueryRowContext(t.Context(), `SELECT COUNT(*),COALESCE(SUM(l.amount_micros),0) FROM publisher_payable_ledger l
JOIN ssp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
JOIN ssp_billable_outbox o ON o.tenant_id=e.tenant_id AND o.event_id=e.event_id
WHERE l.tenant_id=? AND l.publisher_id=? AND e.placement_id=? AND e.creative_id=? AND o.dsp_id=? AND o.status=?`, plan.Tenant[:], plan.Publisher[:], plan.Placement[:], plan.Asset[:], plan.Seat[:], status).Scan(&n, &amount)
	if err != nil || n != 1 || amount != 60 {
		t.Fatalf("rows=%d amount=%d err=%v", n, amount, err)
	}
}

func (f *mediaFlow) requireWin(t *testing.T, p *workerProbe, plan DeliveryPlan) {
	t.Helper()
	var path string
	select {
	case path = <-f.incoming:
	case <-time.After(time.Second):
		t.Fatal("signed win never reached DSP")
	}
	if !strings.HasPrefix(path, "/rtb/v1/win/") {
		t.Fatal("unexpected notice")
	}

	select {
	case <-f.done:
	case <-time.After(time.Second):
		t.Fatal("win did not complete")
	}
	f.callback(t, path, rand.Text()+rand.Text(), 403)
	f.callback(t, path+"&untrusted=1", f.secret, 403)
	f.callback(t, path, f.secret, 200)
	var n int
	if err := p.demand.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM dsp_delivery_event WHERE tenant_id=? AND advertiser_id=? AND campaign_id=? AND line_item_id=? AND event_type='win'", plan.Tenant[:], plan.Advertiser[:], plan.Campaign[:], plan.Line[:]).Scan(&n); err != nil || n != 1 {
		t.Fatalf("win rows=%d err=%v", n, err)
	}
	f.checkBudget(t, p, plan, "60", 0)
}

func checkSpend(t *testing.T, p *workerProbe, plan DeliveryPlan, want int) {
	t.Helper()
	var n, amount int
	err := p.demand.QueryRowContext(t.Context(), `SELECT COUNT(*),COALESCE(SUM(amount_micros),0) FROM advertiser_spend_ledger WHERE tenant_id=? AND advertiser_id=? AND campaign_id=? AND line_item_id=? AND entry_type='billable'`, plan.Tenant[:], plan.Advertiser[:], plan.Campaign[:], plan.Line[:]).Scan(&n, &amount)
	if err != nil || n != want || amount != 60*want {
		t.Fatalf("spend rows=%d micros=%d err=%v", n, amount, err)
	}
}

func (f *mediaFlow) retryCharge(t *testing.T, p *workerProbe, plan DeliveryPlan) {
	t.Helper()
	ctx := t.Context()
	if _, err := p.demand.ExecContext(ctx, "CREATE TRIGGER block_spend BEFORE INSERT ON advertiser_spend_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='spend failure'"); err != nil {
		t.Fatal(err)
	}
	n, err := f.drain()
	if _, drop := p.demand.ExecContext(ctx, "DROP TRIGGER block_spend"); drop != nil {
		t.Fatal(drop)
	}
	if n != 0 || err != nil {
		t.Fatalf("failed spend delivered=%d err=%v", n, err)
	}
	f.checkBudget(t, p, plan, "60", 0)
	var receipts int
	if err := p.demand.QueryRowContext(ctx, "SELECT COUNT(*) FROM budget_reservation_settlement WHERE tenant_id=? AND outcome='billable'", plan.Tenant[:]).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("partial settlement=%d err=%v", receipts, err)
	}
	checkSpend(t, p, plan, 0)
	f.payable(t, p, plan, "pending")
	due := func(status string) {
		// ClaimDue compares against the sender's host clock. Make the test
		// lease unambiguously due even if the container clock runs ahead.
		expired := time.Now().UTC().Add(-time.Second)
		r, err := p.supply.ExecContext(ctx, "UPDATE ssp_billable_outbox SET next_attempt_at=? WHERE tenant_id=? AND status=? AND published_at IS NULL", expired, plan.Tenant[:], status)
		if err != nil {
			t.Fatal(err)
		}
		if count, err := r.RowsAffected(); err != nil || count != 1 {
			t.Fatalf("due=%d err=%v", count, err)
		}
	}
	due("pending")
	if _, err := p.supply.ExecContext(ctx, "CREATE TRIGGER block_ack BEFORE UPDATE ON ssp_billable_outbox FOR EACH ROW BEGIN IF NEW.status='delivered' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='ack failure'; END IF; END"); err != nil {
		t.Fatal(err)
	}
	n, err = f.drain()
	if _, drop := p.supply.ExecContext(ctx, "DROP TRIGGER block_ack"); drop != nil {
		t.Fatal(drop)
	}
	if n != 1 || err != nil {
		t.Fatalf("unacknowledged send=%d err=%v", n, err)
	}
	f.payable(t, p, plan, "sending")
	checkSpend(t, p, plan, 1)
	f.budget(t, p, plan, "0", 2, "billable", 60)
	due("sending")
}

type winningResponse struct {
	BidID   string `json:"bidid"`
	SeatBid []struct {
		Bid []struct {
			ID    string `json:"id"`
			ImpID string `json:"impid"`
			CrID  string `json:"crid"`
			Adm   string
			Ext   struct {
				Openads struct {
					Token string `json:"event_token"`
				}
			}
		}
	}
}

func verifyLinks(t *testing.T, p *workerProbe, pair [2]deliveryCase, flows [2]*mediaFlow, frames [2]string) (clicks [2]string) {
	var refs [2]string
	for i, c := range pair {
		f := flows[i]
		f.inventory(pair[1-i].media, "GET", "", 401)
		f.visit(t, c.media, frames[1-i], 404)
		clicks[i] = f.visit(t, c.media, frames[i], 200)
	}
	for i, c := range pair {
		f := flows[i]
		f.visit(t, c.media, clicks[1-i], 404)
		f.visit(t, pair[1-i].media, clicks[i], 401)
		f.visit(t, c.other, clicks[i], 401)
		refs[i] = f.verifyClick(t, p, c, clicks[i])
	}
	verifyOrders(t, p, pair, refs)
	return clicks
}

func preparedPair(t *testing.T) (*workerProbe, [2]deliveryCase) {
	t.Helper()
	key := func() string { return rand.Text() + rand.Text() }
	p := workerFixture(t, &delegation{openDraftProbe(t), key(), key(), key()})
	a, _ := p.event(t, p.a)
	if err := p.worker.Reconcile(t.Context(), p.owner, p.adv, a); err != nil {
		t.Fatal(err)
	}
	if _, err := p.worker.Next(t.Context(), p.agent, p.adv); err != nil {
		t.Fatal(err)
	}
	pair := p.routes(t)
	return p, pair
}

func (f *mediaFlow) winningBid(t *testing.T, media, body string, plan DeliveryPlan) (string, string) {
	t.Helper()
	var result winningResponse
	f.report(t, media, "/openrtb2/auction", body, 200, &result)
	if len(result.SeatBid) != 1 || len(result.SeatBid[0].Bid) != 1 {
		t.Fatal("missing winner")
	}
	winner := result.SeatBid[0].Bid[0]
	if winner.ID == "" || winner.ID != result.BidID || winner.ImpID != "1" || winner.CrID != deliveryID(plan.Asset) {
		t.Fatal("inconsistent winning bid")
	}
	f.winner = winner.ID
	frame := framePath(t, winner.Adm)
	event := winner.Ext.Openads.Token
	if event == "" {
		t.Fatal("missing token")
	}
	return frame, event
}
