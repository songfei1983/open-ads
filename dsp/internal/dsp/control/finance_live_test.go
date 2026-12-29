//go:build draftlive && inventorylive

package control

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type financeCase struct {
	plan                                                   DeliveryPlan
	entry, requester, reviewer, other, withdrawn, decision string
	version                                                int
	amount                                                 int
	srv                                                    *httptest.Server
}

func financeSetup(t *testing.T, p *workerProbe, pair [2]deliveryCase) [2]financeCase {
	t.Helper()
	var cases [2]financeCase
	cfg, sessions := p.scopes()
	for i, c := range pair {
		plan := c.d.plan
		f := financeCase{plan: plan, decision: ctlCampaign, version: 1, amount: 20 + 10*i}
		for j, dest := range []*string{&f.requester, &f.reviewer, &f.other, &f.withdrawn} {
			id := rbac.ID{byte(71 + j)}
			org := plan.Advertiser
			if j == 2 {
				org = rbac.ID(raw(ctlCampaign))
			}
			draftSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", plan.Tenant[:], id[:])
			draftSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", plan.Tenant[:], id[:], id[:], org[:])
			draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'finance','organization',?)", plan.Tenant[:], id[:], id[:], org[:])
			*dest = rand.Text() + rand.Text()
			subject := rbac.Principal{Tenant: plan.Tenant, Actor: id, Membership: id, Organization: org, Kind: "advertiser", Epoch: plan.Epoch}
			sessions[*dest] = rbac.Session{Subject: subject, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "finance", Scope: "organization", Target: org}}}
		}
		if err := p.demand.QueryRowContext(t.Context(), "SELECT lower(hex(entry_id)) FROM advertiser_spend_ledger WHERE tenant_id=? AND advertiser_id=? AND line_item_id=? AND entry_type='billable' AND amount_micros=60", plan.Tenant[:], plan.Advertiser[:], plan.Line[:]).Scan(&f.entry); err != nil {
			t.Fatal(err)
		}
		cases[i] = f
	}
	pub, err := NewSyntheticPublicationHandler(p.iam, p.supply, p.demand, cfg, sessions, p.worker.files)
	if err != nil {
		t.Fatal(err)
	}
	review := &pubProbe{srv: httptest.NewServer(pub)}
	defer review.srv.Close()
	h, err := lease.NewSyntheticFinance(p.iam, p.supply, p.demand, sessions)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	for i, f := range cases {
		cases[i].srv = srv
		review.post(t, f.requester, draftPath+"/"+ctlCampaign+"/assets/"+deliveryID(f.plan.Asset)+"/approved", 404)
	}
	return cases
}

func (f financeCase) call(t *testing.T, token, action string, want int) string {
	t.Helper()
	body := fmt.Sprintf(`{"entry":"%s","decision":"%s","version":%d,"amount_micros":%d}`, f.entry, f.decision, f.version, f.amount)
	req, err := http.NewRequestWithContext(t.Context(), "POST", f.srv.URL+"/synthetic/v2/reversals/"+action, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Actor", "forged")
	req.Header.Set("X-Tenant-ID", ctlTenant)
	res, err := f.srv.Client().Do(req)
	if want == 0 && errors.Is(err, io.EOF) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s got=%d want=%d", action, res.StatusCode, want)
	}
	if want != 200 {
		return ""
	}
	var receipt struct{ Entry string }
	if err := json.NewDecoder(res.Body).Decode(&receipt); err != nil || len(receipt.Entry) != 32 {
		t.Fatal("invalid receipt")
	}
	return receipt.Entry
}

func (f financeCase) check(t *testing.T, p *workerProbe, n int) {
	t.Helper()
	plan := f.plan
	var count, net, audits int
	err := p.demand.QueryRowContext(t.Context(), `SELECT COUNT(*),SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=? AND advertiser_id=? AND line_item_id=?`, plan.Tenant[:], plan.Advertiser[:], plan.Line[:]).Scan(&count, &net)
	if err != nil || count != 1+n || net != 60-n*f.amount {
		t.Fatalf("entries=%d net=%d err=%v", count, net, err)
	}
	err = p.demand.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM advertiser_spend_audit a JOIN advertiser_spend_ledger l ON l.tenant_id=a.tenant_id AND l.entry_id=a.entry_id AND l.reverses_entry_id=a.reverses_entry_id AND l.amount_micros=a.amount_micros WHERE a.tenant_id=? AND a.reverses_entry_id=UNHEX(?) AND a.actor=? AND a.request_id=? AND a.amount_micros=?`, plan.Tenant[:], f.entry, deliveryID(rbac.ID{72}), ctlCampaign, -f.amount).Scan(&audits)
	if err != nil || audits != n {
		t.Fatalf("audits=%d err=%v", audits, err)
	}
}

func TestFrozenFinance(t *testing.T) {
	p, pair, flows, _, _ := paidPair(t)
	cases := financeSetup(t, p, pair)
	for i, f := range cases {
		f.call(t, f.other, "request", 404)
		f.call(t, cases[1-i].requester, "request", 404)
		f.call(t, f.requester, "request", 202)
		f.call(t, f.requester, "request", 202)
		f.call(t, f.requester, "approve", 404)
		f.call(t, cases[1-i].reviewer, "approve", 404)
		f.call(t, f.other, "approve", 404)
		altered := f
		altered.amount++
		altered.call(t, f.reviewer, "approve", 404)
		altered = f
		altered.version++
		altered.call(t, f.reviewer, "approve", 400)
		f.revokePending(t, p)
		f.call(t, f.withdrawn, "approve", 404)
		f.check(t, p, 0)
	}
	cases[0].failures(t, p)
	t.Run("concurrent", func(t *testing.T) {
		for i, f := range cases {
			t.Run([]string{"A", "B"}[i], func(t *testing.T) {
				t.Parallel()
				receipt := f.reconciled(t, i == 0)
				f.checkDecision(t, p)
				f.call(t, f.other, "status", 404)
				f.call(t, cases[1-i].reviewer, "status", 404)
				if receipt != f.call(t, f.requester, "status", 200) || receipt != f.call(t, f.reviewer, "approve", 200) {
					t.Fatal("replay changed receipt")
				}
				f.check(t, p, 1)
				flows[i].budget(t, p, f.plan, "0", 2, "billable", 60)
				flows[i].payable(t, p, f.plan, "delivered")
			})
		}
	})
	p.vote(t, true)
	cases[1].call(t, cases[1].reviewer, "approve", 503)
	cases[0].call(t, cases[0].requester, "status", 200)
	for _, f := range cases {
		f.check(t, p, 1)
	}
}

func (f financeCase) failures(t *testing.T, p *workerProbe) {
	t.Helper()
	for i, table := range []string{"audit_event", "advertiser_spend_ledger", "advertiser_spend_audit"} {
		db := p.demand
		if i == 0 {
			db = p.iam
		}
		draftSQL(t, db, "CREATE TRIGGER finance_failure BEFORE INSERT ON "+table+" FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='finance failure'")
		f.call(t, f.reviewer, "approve", 503)
		draftSQL(t, db, "DROP TRIGGER finance_failure")
		f.check(t, p, 0)
		f.call(t, f.requester, "status", 404)
		var approved bool
		if err := p.iam.QueryRowContext(t.Context(), "SELECT reviewer IS NOT NULL FROM payment_decision WHERE tenant_id=? AND decision_id=UNHEX(?)", f.plan.Tenant[:], ctlCampaign).Scan(&approved); err != nil || approved != (i != 0) {
			t.Fatalf("approved=%t err=%v", approved, err)
		}
	}
}

// Stop the response after the real handler returns from durable commit. A
// fresh HTTP connection must recover the receipt without another mutation.
func (f financeCase) reconciled(t *testing.T, drop bool) string {
	t.Helper()
	if !drop {
		return f.call(t, f.reviewer, "approve", 200)
	}
	lost := f
	lost.srv = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		out := httptest.NewRecorder()
		f.srv.Config.Handler.ServeHTTP(out, r)
		if out.Code != 200 {
			t.Errorf("unexpected commit status %d", out.Code)
		}
		panic(http.ErrAbortHandler)
	}))
	defer lost.srv.Close()
	lost.call(t, f.reviewer, "approve", 0)
	return f.call(t, f.requester, "status", 200)
}

func (f financeCase) revokePending(t *testing.T, p *workerProbe) {
	t.Helper()
	pending := f
	pending.decision = ctlCreative
	pending.call(t, f.withdrawn, "request", 202)
	draftSQL(t, p.demand, "CREATE TRIGGER fail_pending BEFORE INSERT ON advertiser_spend_audit FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='pending'")
	pending.call(t, f.reviewer, "approve", 503)
	draftSQL(t, p.demand, "DROP TRIGGER fail_pending")
	id := rbac.ID{74}
	draftSQL(t, p.iam, "UPDATE role_binding SET revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=? AND id=?", f.plan.Tenant[:], id[:])
	pending.call(t, f.reviewer, "approve", 404)
	pending.call(t, f.reviewer, "status", 404)
}

func (f financeCase) checkDecision(t *testing.T, p *workerProbe) {
	t.Helper()
	proposer, reviewer := rbac.ID{71}, rbac.ID{72}
	var requests, approvals int
	err := p.iam.QueryRowContext(t.Context(), `SELECT COALESCE(SUM(action_name='payment.request' AND actor_id=?),0),COALESCE(SUM(action_name='payment.approve' AND actor_id=?),0) FROM audit_event WHERE tenant_id=? AND resource_type='payment_decision' AND resource_id=UNHEX(?) AND outcome='allow'`, proposer[:], reviewer[:], f.plan.Tenant[:], f.decision).Scan(&requests, &approvals)
	if err != nil || requests != 1 || approvals != 1 {
		t.Fatalf("requests=%d approvals=%d err=%v", requests, approvals, err)
	}
}
