//go:build draftlive && inventorylive

package control

import (
	"crypto/rand"
	"crypto/sha256"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

type deliveryCase struct {
	observe                     func(*synthetic.Route)
	d                           *SyntheticDelivery
	media, actor, review, other string
}

func (p *workerProbe) routes(t *testing.T) [2]deliveryCase {
	t.Helper()
	cfg, sessions := p.scopes()
	var cases [2]deliveryCase
	pub := rbac.ID{31}
	for i, id := range []rbac.ID{p.a, p.b} {
		k := deliveryCase{media: rand.Text() + rand.Text(), review: rand.Text() + rand.Text(), actor: []string{p.owner, p.agent}[i]}
		epoch := uint64(i + 1)
		k.other = rand.Text() + rand.Text()
		for token, pub := range map[string]rbac.ID{k.media: pub, k.other: {39}} {
			draftSQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,HEX(?),'publisher')", id[:], pub[:], pub[:])
			draftSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], pub[:])
			draftSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id[:], pub[:], pub[:], pub[:])
			draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'publisher_operator','publisher',?)", id[:], pub[:], pub[:], pub[:])
			principal := rbac.Principal{Tenant: id, Actor: pub, Membership: pub, Organization: pub, Kind: "publisher", Epoch: epoch}
			sessions[token] = rbac.Session{Subject: principal, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: pub}}}
		}
		principal := rbac.Principal{Tenant: id, Epoch: epoch}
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
		plan := DeliveryPlan{Tenant: id, Publisher: pub, Placement: rbac.ID{35}, Advertiser: p.adv, Seat: rbac.ID{32}, Campaign: rbac.ID{33}, Line: rbac.ID{34}, Epoch: uint64(i + 1), Asset: rbac.ID(asset), Event: rbac.ID(event), Digest: sha256.Sum256(uploadPNG(t, 8)), CPM: 60000, Limit: 1000}
		cases[i].d, err = NewSyntheticDelivery(w, plan)
		if err != nil {
			t.Fatal(err)
		}
	}
	return cases
}

func (p *workerProbe) approveRoutes(t *testing.T) func(*testing.T) {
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
		if d.Approve(ctx, c.other, c.actor, c.review, plan) == nil {
			t.Fatal("wrong media organization")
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
		c.audit(t, p, []rbac.ID{{4}, {8}}[i])
	}
	verifyLoss := mediaJourney(t, p, pair)
	return func(t *testing.T) { pair[1].checkRevoked(t); verifyLoss(t) }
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

func (c deliveryCase) audit(t *testing.T, p *workerProbe, actor rbac.ID) {
	t.Helper()
	d := c.d.plan
	var n int
	err := p.demand.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM synthetic_delivery d
JOIN synthetic_publish_receipt r ON r.tenant_id=d.tenant_id AND r.event_id=d.source_event AND r.actor_id=d.actor_id AND r.asset_id=d.asset_id AND r.advertiser_id=d.advertiser_id
JOIN synthetic_upload_receipt u ON u.tenant_id=d.tenant_id AND u.asset_id=d.asset_id AND u.actor_id=d.actor_id AND u.digest=?
WHERE d.tenant_id=? AND d.epoch=? AND d.actor_id=? AND d.reviewer_id=? AND d.media_actor=? AND d.campaign_id<>r.campaign_id`, d.Digest[:], d.Tenant[:], d.Epoch, actor[:], raw(deliveryID(rbac.ID{14})), d.Publisher[:]).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("delivery audit rows=%d err=%v", n, err)
	}
}
