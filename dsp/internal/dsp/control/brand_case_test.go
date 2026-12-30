//go:build draftlive && inventorylive && consentlive && qualitylive

package control

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

type paidCase struct {
	plan         DeliveryPlan
	event        [16]byte
	frame        identity.BrandFrame
	bid, receipt string
	keys         [3]string
}

func (c paidCase) balances(t *testing.T, p *workerProbe) string {
	t.Helper()
	plan := c.plan
	if paidEvent(t, p, plan, c.bid, c.frame) != c.event {
		t.Fatal("source changed")
	}
	checkSpend(t, p, plan, 1)
	var payable, spend string
	err := p.supply.QueryRowContext(t.Context(), `SELECT CONCAT(HEX(entry_id),recorded_at) FROM publisher_payable_ledger
 WHERE tenant_id=? AND source_event_id=? AND publisher_id=? AND amount_micros=60 AND entry_type='billable'`, plan.Tenant[:], c.event[:], plan.Publisher[:]).Scan(&payable)
	if err != nil {
		t.Fatal("payable", err)
	}
	err = p.demand.QueryRowContext(t.Context(), `SELECT CONCAT(HEX(l.entry_id),HEX(e.event_id),l.recorded_at)
 FROM advertiser_spend_ledger l JOIN dsp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
 WHERE l.tenant_id=? AND l.advertiser_id=? AND l.line_item_id=? AND l.campaign_id=? AND l.amount_micros=60 AND l.currency='USD'
 AND l.entry_type='billable' AND BINARY e.auction_id=? AND BINARY e.bid_id=? AND e.imp_id='1'`,
		plan.Tenant[:], plan.Advertiser[:], plan.Line[:], plan.Campaign[:], hex.EncodeToString(c.frame.Auction[:]), c.bid).Scan(&spend)
	if err != nil {
		t.Fatal("spend", err)
	}
	return payable + "/" + spend
}

func (c *paidCase) grants(t *testing.T, p *workerProbe, sessions map[string]rbac.Session) {
	t.Helper()
	plan := c.plan
	id, adv, last := plan.Tenant, plan.Advertiser, rbac.ID{88}
	draftSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], last[:])
	draftSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id[:], last[:], last[:], adv[:])
	draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'reviewer','advertiser',?)", id[:], last[:], last[:], adv[:])
	for i, actor := range []rbac.ID{{14}, plan.Publisher, last} {
		role, kind, target := "reviewer", "advertiser", adv
		if i == 1 {
			role, kind, target = "publisher_operator", "publisher", plan.Publisher
		}
		action := []string{"decide", "appeal", "close"}[i]
		draftSQL(t, p.iam, "INSERT INTO synthetic_ticket_grant(tenant_id,binding_id,ticket_id,action_key,epoch) VALUES(?,?,?,?,?)", id[:], actor[:], c.event[:], "quality.ticket."+action, plan.Epoch)
		who := rbac.Principal{Tenant: id, Actor: actor, Membership: actor, Organization: target, Kind: kind, Epoch: plan.Epoch}
		c.keys[i] = rand.Text() + rand.Text()
		sessions[c.keys[i]] = rbac.Session{Subject: who, Grants: []rbac.Binding{{Role: role, Scope: kind, Target: target}}, Expires: time.Now().Add(time.Minute)}
	}
}

func reviewPaid(t *testing.T, p *workerProbe, flows [2]*mediaFlow, cases [2]paidCase, retire [2]func() bool) {
	sessions := map[string]rbac.Session{}
	var before [2]string
	for i, c := range cases {
		before[i] = c.balances(t, p)
		open := synthetic.PaidReview(p.supply, c.frame, c.plan.Seat, c.bid)
		wrong := c.frame
		wrong.Classification++
		for _, bad := range []string{wrong.Digest(), cases[1-i].receipt, ""} {
			if open(t.Context(), c.event, bad) == nil {
				t.Fatal("foreign receipt")
			}
		}
		if err := open(t.Context(), c.event, c.receipt); err != nil {
			t.Fatal(err)
		}
		if open(t.Context(), c.event, c.receipt) == nil {
			t.Fatal("duplicate source")
		}
		cases[i].grants(t, p, sessions)
	}
	fence, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil {
		t.Fatal(err)
	}
	access, err := fence.NewCampaignAccess(sessions)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(synthetic.PaidTickets(access))
	defer srv.Close()
	for i, c := range cases {
		c.review(t, srv, cases[1-i].keys)
		c.audit(t, p)
		if retire[i] == nil || !retire[i]() || retire[i]() {
			t.Fatal("expected one shadow withdrawal")
		}
	}
	for i, c := range cases {
		flows[i].payable(t, p, c.plan, "delivered")
		flows[i].budget(t, p, c.plan, "0", 2, "billable", 60)
		if before[i] != c.balances(t, p) {
			t.Fatal("billing changed")
		}
	}
}

func (c paidCase) review(t *testing.T, s *httptest.Server, foreign [3]string) {
	post := func(i int, token, path string, status, version int) {
		t.Helper()
		key := strings.Repeat(fmt.Sprintf("%02x", i+1), 16)
		body := fmt.Sprintf(`{"action":"%s","version":%d,"result":"%s","evidence":"%s"}`, []string{"decide", "appeal", "close"}[i], i+1, []string{"block", "review", "allow"}[i], key)
		req, err := http.NewRequestWithContext(t.Context(), "POST", s.URL+"/admin/v2/quality/tickets/"+hex.EncodeToString(c.event[:])+"/"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Idempotency-Key", key)
		res, err := s.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer closeResource(res.Body)
		data, err := io.ReadAll(io.LimitReader(res.Body, 128))
		want := ""
		if version != 0 {
			want = fmt.Sprintf(`{"version":%d}`, version)
		}
		if err != nil || res.StatusCode != status || string(data) != want {
			t.Fatalf("action %d status %d want %d", i, res.StatusCode, status)
		}
	}
	for i, key := range c.keys {
		post(i, foreign[i], "actions", 404, 0)
		post(i, c.keys[(i+1)%3], "actions", 404, 0)
		post(i, key, "actions", 200, i+2)
		post(i, key, "actions", 200, i+2)
	}
	for i, key := range c.keys {
		post(i, key, "receipt", 200, i+2)
	}
}

func (c paidCase) audit(t *testing.T, p *workerProbe) {
	var rows, actors int
	var elapsed int64
	err := p.supply.QueryRowContext(t.Context(), `SELECT COUNT(*),COUNT(DISTINCT a.actor),
 TIMESTAMPDIFF(MICROSECOND,MAX(IF(a.version=2,a.observed_at,NULL)),MAX(IF(a.version=4,a.observed_at,NULL))) FROM synthetic_ticket q
 JOIN synthetic_ticket_action a USING(tenant_id,ticket_id)
 JOIN ssp_delivery_event e ON q.tenant_id=e.tenant_id AND q.ticket_id=e.event_id
 JOIN publisher_payable_ledger l ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id
 WHERE q.tenant_id=? AND q.ticket_id=? AND q.publisher_id=? AND q.property_id=? AND q.advertiser_id=? AND q.version=4
 AND q.rule_version=? AND q.policy_version=? AND a.epoch=? AND a.actor=a.membership
 AND q.evidence=UNHEX(LEFT(SHA2(CONCAT('open-ads/review/v1/',?,HEX(e.event_id),HEX(l.entry_id),HEX(e.source_event_key)),256),32))`,
		c.plan.Tenant[:], c.event[:], c.plan.Publisher[:], c.frame.Property[:], c.plan.Advertiser[:], c.frame.Supply, c.frame.Policy, c.plan.Epoch, c.receipt).Scan(&rows, &actors, &elapsed)
	if err != nil || rows != 3 || actors != 3 || elapsed < 0 {
		t.Fatal("ticket audit", rows, actors, err)
	}
	t.Logf("synthetic decision to closure %d us", elapsed)
}
