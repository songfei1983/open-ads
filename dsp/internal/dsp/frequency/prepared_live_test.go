//go:build frequencylive && budgetpair

package frequency

import (
	"database/sql"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreparedPair(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	base := budgetRequest(t, db)
	r, err := prepare(ctx, db, base, 7)
	if err != nil || r.Bid.Bid == base.Bid.Bid {
		t.Fatal("missing independent bid", err)
	}
	if _, e := prepare(ctx, db, base, 7); e == nil {
		t.Fatal("replaced opportunity")
	}
	c := budgetPair(t, db, r, true)
	v := permitFixture(t, db, r)
	bad := v
	bad.binding[0]++
	wrong := r
	wrong.Bid.Bid[0]++
	if c.enterPrepared(ctx, r, bad, 7) != observeOnly || c.enterPrepared(ctx, r, v, 8) != observeOnly || c.enterPrepared(ctx, wrong, v, 7) != observeOnly {
		t.Fatal("misbound admission")
	}
	balances(t, c, r, 100)
	if c.enterPrepared(ctx, r, v, 7) != dualReady {
		t.Fatal("pair failed")
	}
	if c.enterPrepared(ctx, r, v, 7) != observeOnly {
		t.Fatal("replay")
	}
	balances(t, c, r, 93)
	if !c.observed(ctx, r, v, 7) {
		t.Fatal("missing budget receipt")
	}
	wrong.Earliest = wrong.Earliest.Add(time.Nanosecond)
	if c.observed(ctx, wrong, v, 7) || c.observed(ctx, r, bad, 7) {
		t.Fatal("unbound observation")
	}
}

func TestPreparedCommitLoss(t *testing.T) {
	for _, after := range []bool{false, true} {
		db := liveDB(t)
		ctx := t.Context()
		r, err := prepare(ctx, db, budgetRequest(t, db), 7)
		if err != nil {
			t.Fatal(err)
		}
		v := permitFixture(t, db, r)
		var fired atomic.Bool
		c := budgetPair(t, commitDB(t, after, &fired), r, true)
		if c.enterPrepared(ctx, r, v, 7) != observeOnly || !fired.Load() {
			t.Fatal("unknown admitted")
		}
		waitForGuard(t, db, r)
		observeAttempt(t, r, observeOnly)
		fresh := budgetPair(t, liveDB(t), r, false)
		if fresh.observed(ctx, r, v, 7) != after {
			t.Fatal("wrong commit observation")
		}
		permitRow(t, db, r, v, after, false)
		balances(t, c, r, 93)
	}
}

func TestPreparedClosed(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	base := budgetRequest(t, db)
	if _, err := prepare(ctx, db, base, 0); err == nil {
		t.Fatal("zero risk")
	}
	r, err := prepare(ctx, db, base, 7)
	if err != nil {
		t.Fatal(err)
	}
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, true)
	execLive(t, db, closeSQL, fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket))
	if c.enterPrepared(ctx, r, v, 7) != observeOnly || c.enterPrepared(ctx, r, permit{}, 7) != observeOnly || c.observed(ctx, badTenant(r), v, 7) {
		t.Fatal("closed or foreign")
	}
	balances(t, c, r, 100)
	countRows(t, db, r, 0, 0)
}

func TestPreparedCapacity(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r, err := prepare(ctx, db, budgetRequest(t, db), 7)
	if err != nil {
		t.Fatal(err)
	}
	for i := byte(10); i < 13; i++ {
		book(t, db, opportunity(r, i))
	}
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, true)
	if c.enterPrepared(ctx, r, v, 7) != compensationCandidate || c.observed(ctx, r, v, 7) {
		t.Fatal("capacity not sealed")
	}
	observeAttempt(t, r, compensationCandidate)
	balances(t, c, r, 93)
}

func TestDedicatedLineScope(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r := budgetRequest(t, db)
	c := &coordinator{db: db, tenant: r.Tenant, dedicatedLine: ID{22}}
	if _, e := c.prepareLine(ctx, r, 7); e == nil {
		t.Fatal("overrode line cap")
	}
	r.Limits = r.Limits[1:]
	if _, e := c.prepareLine(ctx, r, 7); e == nil {
		t.Fatal("unregistered line")
	}
	installCampaign(t, db, r)
	installCampaignLine(t, c, r)
	r.Limits[0].Resource[0]++
	if _, e := c.prepareLine(ctx, r, 7); e == nil {
		t.Fatal("foreign advertiser")
	}
	r.Limits[0].Resource[0]--
	q, e := c.prepareLine(ctx, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	execLive(t, db, "UPDATE line_item SET status='paused' WHERE tenant_id=? AND line_item_id=?", r.Tenant[:], c.dedicatedLine[:])
	v := permit{ticket: [32]byte{1}, binding: [32]byte{2}}
	if c.enterPrepared(ctx, q, v, 7) != observeOnly || c.matchesCampaign(ctx, q) {
		t.Fatal("paused campaign line")
	}
}

func installCampaign(t *testing.T, db *sql.DB, r Request) {
	tenant, adv, campaign := r.Tenant[:], r.Limits[0].Resource[:], r.Limits[1].Resource[:]
	execLive(t, db, "INSERT INTO tenant(tenant_id,display_name,status,default_currency,created_at,updated_at,version) VALUES(?,'synthetic','active','USD',NOW(),NOW(),1)", tenant)
	execLive(t, db, "INSERT INTO advertiser(tenant_id,advertiser_id,status,default_currency,version,updated_at) VALUES(?,?,'active','USD',1,NOW())", tenant, adv)
	execLive(t, db, "INSERT INTO campaign(tenant_id,campaign_id,advertiser_id,status,starts_at,version,updated_at) VALUES(?,?,?,'active',NOW(),1,NOW())", tenant, campaign, adv)
}

func installCampaignLine(t *testing.T, c *coordinator, r Request) {
	execLive(t, c.db, `INSERT INTO line_item(tenant_id,line_item_id,campaign_id,status,currency,bid_cpm_micros,daily_budget_micros,lifetime_budget_micros,targeting_version,version,updated_at)
 VALUES(?,?,?,'active','USD',7000,100,100,1,1,NOW())`, r.Tenant[:], c.dedicatedLine[:], r.Limits[1].Resource[:])
}
