//go:build draftlive

package control

import (
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type deliveryCase struct {
	d                    *SyntheticDelivery
	media, actor, review string
}

func (p *workerProbe) routes(t *testing.T) [2]deliveryCase {
	t.Helper()
	cfg, sessions := p.scopes()
	var cases [2]deliveryCase
	pub := rbac.ID{31}
	for i, id := range []rbac.ID{p.a, p.b} {
		k := deliveryCase{media: rand.Text() + rand.Text(), review: rand.Text() + rand.Text(), actor: []string{p.owner, p.agent}[i]}
		epoch := uint64(i + 1)
		draftSQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'same-media','publisher')", id[:], pub[:])
		draftSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], pub[:])
		draftSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id[:], pub[:], pub[:], pub[:])
		draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'publisher_operator','publisher',?)", id[:], pub[:], pub[:], pub[:])
		principal := rbac.Principal{Tenant: id, Actor: pub, Membership: pub, Organization: pub, Kind: "publisher", Epoch: epoch}
		sessions[k.media] = rbac.Session{Subject: principal, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: pub}}}
		principal.Actor, principal.Membership, principal.Kind, principal.Organization = rbac.ID{14}, rbac.ID{14}, "advertiser", p.adv
		sessions[k.review] = rbac.Session{Subject: principal, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "reviewer", Scope: "advertiser", Target: p.adv}}}
		cases[i] = k
	}
	w, err := NewSyntheticPausedWorker(p.iam, p.supply, p.demand, cfg, sessions, p.worker.files, p.worker.cache)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []rbac.ID{p.a, p.b} {
		var asset, event []byte
		if err := p.demand.QueryRowContext(t.Context(), "SELECT asset_id,event_id FROM synthetic_publish_receipt WHERE tenant_id=?", id[:]).Scan(&asset, &event); err != nil {
			t.Fatal(err)
		}
		plan := DeliveryPlan{Tenant: id, Publisher: pub, Advertiser: p.adv, Seat: rbac.ID{32}, Campaign: rbac.ID{33}, Line: rbac.ID{34}, Epoch: uint64(i + 1), Asset: rbac.ID(asset), Event: rbac.ID(event), Digest: sha256.Sum256(uploadPNG(t, 8)), CPM: 60000, Limit: 1000}
		cases[i].d, err = NewSyntheticDelivery(w, plan)
		if err != nil {
			t.Fatal(err)
		}
	}
	return cases
}

func (p *workerProbe) approveRoutes(t *testing.T) deliveryCase {
	t.Helper()
	ctx := t.Context()
	pair := p.routes(t)
	for i, c := range pair {
		d := c.d
		plan := d.plan
		if _, err := d.Snapshot(ctx, c.media, c.actor, plan); err == nil {
			t.Fatal("unapproved")
		}
		if d.Approve(ctx, pair[1-i].media, c.actor, c.review, plan) == nil || d.Approve(ctx, c.media, c.actor, pair[1-i].review, plan) == nil || d.Approve(ctx, c.media, c.actor, c.actor, plan) == nil {
			t.Fatal("approval bypass")
		}
		draftSQL(t, p.demand, "CREATE TRIGGER reject_delivery BEFORE INSERT ON synthetic_delivery FOR EACH ROW SIGNAL SQLSTATE '45000'")
		if d.Approve(ctx, c.media, c.actor, c.review, plan) == nil {
			t.Fatal("missing audit")
		}
		draftSQL(t, p.demand, "DROP TRIGGER reject_delivery")
		for range 2 {
			if err := d.Approve(ctx, c.media, c.actor, c.review, plan); err != nil {
				t.Fatal(err)
			}
		}
		c.verify(t, p)
	}
	return pair[1]
}

func (c deliveryCase) verify(t *testing.T, p *workerProbe) {
	t.Helper()
	ctx := t.Context()
	plan := c.d.plan
	wrong := plan
	for _, field := range []*rbac.ID{&wrong.Tenant, &wrong.Advertiser, &wrong.Publisher, &wrong.Seat, &wrong.Line, &wrong.Asset} {
		*field = rbac.ID{91}
		if _, err := c.d.Snapshot(ctx, c.media, c.actor, wrong); err == nil {
			t.Fatal("foreign route")
		}
		wrong = plan
	}
	m, err := c.d.Snapshot(ctx, c.media, c.actor, plan)
	if err != nil {
		t.Fatal(err)
	}
	line := deliveryID(plan.Line)
	if !m.Campaigns[deliveryID(plan.Campaign)].Active || !m.LineItems[line].Active || m.Creatives[deliveryID(plan.Asset)].AssetMeta.Width != 8 || len(m.Campaigns) != 1 {
		t.Fatal("invalid delivery snapshot")
	}
	store, err := lease.NewSQLBudgetStore(p.demand, deliveryID(plan.Tenant))
	if err != nil {
		t.Fatal(err)
	}
	grants, err := store.AllocateRuntimeGrants(ctx, line, "local", "same", 80, time.Now().UTC())
	if err != nil || len(grants) != 2 {
		t.Fatalf("grants %v %v", len(grants), err)
	}
	var count int
	if err := p.demand.QueryRowContext(ctx, "SELECT COUNT(*) FROM campaign WHERE tenant_id=? AND campaign_id=UNHEX(?) AND status='paused'", plan.Tenant[:], ctlCampaign).Scan(&count); err != nil || count != 1 {
		t.Fatal("source changed")
	}
}

func (delivery deliveryCase) checkRevoked(t *testing.T) {
	t.Helper()
	if _, err := delivery.d.Snapshot(t.Context(), delivery.media, delivery.actor, delivery.d.plan); err == nil {
		t.Fatal("revoked delivery")
	}
}
