//go:build draftlive

package control

import (
	"crypto/rand"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type delegation struct {
	*draftProbe
	owner, agent, finance string
}

func (d *delegation) provision(t *testing.T) {
	p := d.draftProbe
	p.seed(t)
	adv, other := raw(ctlItem), raw(ctlCampaign)
	for _, id := range []rbac.ID{p.a, p.b} {
		draftSQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'unassigned','advertiser')", id[:], other)
		draftSQL(t, p.demand, "INSERT INTO advertiser(tenant_id,advertiser_id,status,default_currency,version,updated_at) VALUES (?,?,'active','USD',1,UTC_TIMESTAMP(6))", id[:], other)
	}
	agency := rbac.ID{8}
	finance := rbac.ID{11}
	draftSQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'agency','agency')", p.b[:], agency[:])
	for _, id := range []rbac.ID{{8}, {9}, {10}, {11}} {
		draftSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.b[:], id[:])
		draftSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.b[:], id[:], id[:], agency[:])
		if id[0] == 9 || id[0] == 10 {
			draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'tenant_admin','tenant',?)", p.b[:], id[:], id[:], p.b[:])
		}
	}
	draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'finance','organization',?)", p.b[:], finance[:], finance[:], adv)
	d.vote(t, false)
}

func (d *delegation) vote(t *testing.T, revoke bool) {
	f, err := rbac.NewFence(d.iam, d.supply, d.demand)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{uuid.NewString(), uuid.NewString()}
	users := map[string]rbac.Session{}
	for i, key := range keys {
		id := rbac.ID{byte(9 + i)}
		p := rbac.Principal{Actor: id, Membership: id, Tenant: d.b, Kind: "agency", Organization: rbac.ID{8}, Epoch: 1}
		if revoke {
			p.Epoch = 2
		}
		users[key] = rbac.Session{Subject: p, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "tenant_admin", Scope: "tenant", Target: d.b}}}
	}
	h, err := f.NewFencedHandler(users)
	if err != nil {
		t.Fatal(err)
	}
	method, path, status := "POST", "/admin/v2/role-bindings", 201
	body := fmt.Sprintf(`{"membership_id":"%s","role":"agency_operator","scope_type":"advertiser","scope_id":"%s"}`, uuid.UUID{8}, uuid.UUID(raw(ctlItem)))
	if revoke {
		var id uuid.UUID
		if err := d.iam.QueryRowContext(t.Context(), "SELECT id FROM role_binding WHERE tenant_id=? AND role_name='agency_operator'", d.b[:]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		method, path, status, body = "DELETE", path+"/"+id.String(), 204, ""
	}
	request := uuid.NewString()
	for i, want := range []int{202, 409, status} {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+keys[i/2])
		r.Header.Set("Idempotency-Key", request)
		r.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s vote %d = %d want %d", method, i, w.Code, want)
		}
	}
}

func openDelegation(t *testing.T) *delegation {
	token := func() string { return rand.Text() + rand.Text() }
	d := &delegation{openDraftProbe(t), token(), token(), token()}
	d.provision(t)
	cfg, sessions := d.scopes()
	h, err := NewSyntheticCampaignHandler(d.iam, d.supply, d.demand, cfg, sessions)
	if err != nil {
		t.Fatal(err)
	}
	d.server = httptest.NewServer(h)
	t.Cleanup(d.server.Close)
	return d
}

func (d *delegation) verify(t *testing.T) {
	owner, agent := rbac.ID{4}, rbac.ID{8}
	var receipts, campaigns, outbox, events int
	err := d.demand.QueryRowContext(t.Context(), `SELECT COUNT(*),(SELECT COUNT(*) FROM campaign),(SELECT COUNT(*) FROM dsp_config_outbox) FROM synthetic_campaign_receipt
 WHERE advertiser_id=? AND ((tenant_id=? AND actor_id=? AND epoch=1) OR (tenant_id=? AND actor_id=? AND epoch=2))`, raw(ctlItem), d.a[:], owner[:], d.b[:], agent[:]).Scan(&receipts, &campaigns, &outbox)
	if err != nil || receipts != 2 || campaigns != 2 || outbox != 0 {
		t.Fatal(err, receipts, campaigns, outbox)
	}
	err = d.iam.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_event WHERE tenant_id=? AND outcome='allow' AND (action_name LIKE 'binding.grant.%' OR action_name LIKE 'binding.revoke.%')`, d.b[:]).Scan(&events)
	if err != nil || events != 4 {
		t.Fatal(err, events)
	}
}

func TestDraftDelegation(t *testing.T) {
	d := openDelegation(t)
	a := d.request(t, d.owner, "POST", draftPath, draftBody, 201)
	b := d.request(t, d.agent, "POST", draftPath, draftBody, 201)
	if d.request(t, d.agent, "POST", draftPath, draftBody, 201).ID != b.ID {
		t.Fatal("replay")
	}
	d.request(t, d.agent, "GET", draftPath+"/"+a.ID, "", 404)
	d.request(t, d.owner, "GET", draftPath+"/"+b.ID, "", 404)
	other := strings.Replace(draftPath, ctlItem, ctlCampaign, 1)
	for _, token := range []string{d.owner, d.agent} {
		d.request(t, token, "POST", other, draftBody, 404)
		d.request(t, token, "GET", other+"/"+b.ID, "", 404)
	}
	d.request(t, d.finance, "POST", draftPath, draftBody, 404)
	d.request(t, d.finance, "GET", draftPath+"/"+b.ID, "", 404)
	d.vote(t, true)
	d.request(t, d.agent, "POST", draftPath, draftBody, 503)
	d.request(t, d.agent, "GET", draftPath+"/"+b.ID, "", 503)
	d.request(t, d.owner, "GET", draftPath+"/"+a.ID, "", 200)
	d.verify(t)
}

func (d *delegation) scopes() ([]DraftTenant, map[string]rbac.Session) {
	adv, other := rbac.ID(raw(ctlItem)), rbac.ID(raw(ctlCampaign))
	a := rbac.Principal{Tenant: d.a, Actor: rbac.ID{4}, Membership: rbac.ID{5}, Organization: adv, Kind: "advertiser", Epoch: 1}
	b := rbac.Principal{Tenant: d.b, Actor: rbac.ID{8}, Membership: rbac.ID{8}, Organization: rbac.ID{8}, Kind: "agency", Epoch: 2}
	finance := b
	finance.Actor, finance.Membership = rbac.ID{11}, rbac.ID{11}
	end := time.Now().Add(2 * time.Minute)
	sessions := map[string]rbac.Session{
		d.owner: {Subject: a, Expires: end, Grants: []rbac.Binding{{Role: "advertiser_operator", Scope: "advertiser", Target: adv}}},
		// Deliberately wider ceiling than persisted assignment.
		d.agent:   {Subject: b, Expires: end, Grants: []rbac.Binding{{Role: "agency_operator", Scope: "advertiser", Target: adv}, {Role: "agency_operator", Scope: "advertiser", Target: other}}},
		d.finance: {Subject: finance, Expires: end, Grants: []rbac.Binding{{Role: "finance", Scope: "organization", Target: adv}}},
	}
	cfg := []DraftTenant{{d.a, []rbac.ID{adv, other}}, {d.b, []rbac.ID{adv, other}}}
	return cfg, sessions
}
