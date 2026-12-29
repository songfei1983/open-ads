package control

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/identity/rbac"
)

func TestPausedWorkerBoundary(t *testing.T) {
	ctx := t.Context()
	fs, m, data, _ := bannerFixture(t)
	digest := sha256.Sum256(data)
	payload, err := json.Marshal(domain.Campaign{ID: ctlCampaign, StartsAt: contractDay})
	if err != nil {
		t.Fatal(err)
	}
	claim := resourceCall("SELECT o.event_id", ctlItem, raw(ctlCreative), raw(ctlCampaign), raw(ctlItem), raw(ctlCampaign), digest[:], payload, 1, 1, m.AssetRef, true)
	miss := resourceCall("SELECT o.event_id", ctlItem)
	state := func(tail ...dbCall) *PausedWorker {
		iam := contractStore(t, tenantCall("SELECT t.epoch", int64(7), int64(7)), tenantCall("SELECT 1 FROM tenant", int64(1)))
		supply := contractStore(t)
		plan := make([]dbCall, 0, 2+len(tail))
		plan = append(plan, call("BEGIN"), tenantCall("FROM tenant_fence", int64(7)))
		demand := contractStore(t, append(plan, tail...)...)
		p := rbac.Principal{Tenant: rbac.ID(raw(ctlTenant)), Actor: rbac.ID{2}, Membership: rbac.ID{3}, Organization: rbac.ID(raw(ctlItem)), Kind: "advertiser", Epoch: 7}
		s := rbac.Session{Subject: p, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "advertiser_operator", Scope: "advertiser", Target: p.Organization}}}
		client := &valkey.Client{}
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}
		w, err := NewSyntheticPausedWorker(iam.db, supply.db, demand.db, []DraftTenant{{p.Tenant, []rbac.ID{p.Organization}}}, map[string]rbac.Session{ctlCreative: s}, fs, client)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	adv := rbac.ID(raw(ctlItem))
	rollback := call("ROLLBACK")
	if id, err := state(miss, rollback).Next(ctx, ctlCreative, adv); id != "" || err != nil {
		t.Fatal(id, err)
	}
	if err := state(miss, rollback).Reconcile(ctx, ctlCreative, adv, ctlCreative); !errors.Is(err, rbac.ErrHidden) {
		t.Fatal(err)
	}
	projection := tenantCall("SELECT c.status", "paused", "active", contractDay, nil)
	if _, err := state(claim, projection, rollback).Read(ctx, ctlCreative, adv, ctlCreative); !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal(err)
	}
	if err := state(claim, projection, rollback).Reconcile(ctx, ctlCreative, adv, ctlCreative); !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal(err)
	}
	if _, err := state(claim, tenantCall("SELECT c.status", "active", "active", contractDay, nil), rollback).Next(ctx, ctlCreative, adv); !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal(err)
	}
}
