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
)

func TestPublisherWin(t *testing.T) {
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
	var flows [2]*mediaFlow
	var events [2]string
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
		flows[i] = c.openMedia(t, p)
		body := `{"id":"same","imp":[{"id":"1","tagid":"` + deliveryID(plan.Placement) + `","banner":{"w":8,"h":2}}],"site":{"domain":"example.test"}}`
		var result struct {
			SeatBid []struct {
				Bid []struct {
					Ext struct {
						Openads struct {
							Token string `json:"event_token"`
						}
					}
				}
			}
		}
		flows[i].report(t, c.media, "/openrtb2/auction", body, 200, &result)
		if len(result.SeatBid) != 1 || len(result.SeatBid[0].Bid) != 1 {
			t.Fatal("missing winner")
		}
		events[i] = result.SeatBid[0].Bid[0].Ext.Openads.Token
		if events[i] == "" {
			t.Fatal("missing token")
		}
	}
	for i, c := range pair {
		f := flows[i]
		f.impression(t, c.media, events[1-i], 400)
		f.impression(t, pair[1-i].media, events[i], 401)
		f.impression(t, c.media, events[i], 202)
		f.impression(t, c.media, events[i], 200)
		f.payable(t, p, c.d.plan)
	}
	p.vote(t, true)
	flows[1].impression(t, pair[1].media, events[1], 503)
	flows[1].payable(t, p, pair[1].d.plan)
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

func (f *mediaFlow) payable(t *testing.T, p *workerProbe, plan DeliveryPlan) {
	t.Helper()
	var n, amount int
	err := p.supply.QueryRowContext(t.Context(), `SELECT COUNT(*),COALESCE(SUM(l.amount_micros),0) FROM publisher_payable_ledger l
JOIN ssp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
JOIN ssp_billable_outbox o ON o.tenant_id=e.tenant_id AND o.event_id=e.event_id
WHERE l.tenant_id=? AND l.publisher_id=? AND e.placement_id=? AND e.creative_id=? AND o.dsp_id=? AND o.status='pending'`, plan.Tenant[:], plan.Publisher[:], plan.Placement[:], plan.Asset[:], plan.Seat[:]).Scan(&n, &amount)
	if err != nil || n != 1 || amount != 60 {
		t.Fatalf("rows=%d amount=%d err=%v", n, amount, err)
	}
}
