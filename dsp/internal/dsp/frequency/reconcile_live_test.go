//go:build frequencylive && budgetpair

package frequency

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func TestReconcileReturn(t *testing.T) {
	c, r, v := returnCase(t, true)
	ctx := t.Context()
	if c.reconcile(ctx, r, v) || !c.returnRisk(ctx, r, v, false) {
		t.Fatal("open receipt")
	}
	bad := v
	bad.binding[0]++
	if c.reconcile(ctx, r, bad) || !c.reconcile(ctx, r, v) {
		t.Fatal("terminal binding")
	}
	fresh := budgetPair(t, liveDB(t), r, false)
	if fresh.reconcile(ctx, r, v) {
		t.Fatal("duplicate checkpoint")
	}
	assertPinned(t, fresh, r, 1)
	restartCache(t, c, r, v)
	execLive(t, c.db, "UPDATE fc_guard SET gen=gen+1 WHERE tenant=?", r.Tenant[:])
	if c.returnRisk(ctx, r, v, true) {
		t.Fatal("stale guard")
	}
}

func assertPinned(t *testing.T, c *coordinator, r Request, records int) {
	ctx := t.Context()
	store, e := lease.NewSQLBudgetStore(c.db, fmt.Sprintf("%x", r.Tenant))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.ReclaimExpiredLeases(ctx, time.Now().Add(time.Hour)); e == nil {
		t.Fatal("unproven reclaim")
	}
	if _, e = store.AllocateRuntimeGrants(ctx, fmt.Sprintf("%x", r.Limits[0].Resource), "frequency-pair", "second", 100, time.Now()); !errors.Is(e, lease.ErrInsufficientBudget) {
		t.Fatal(e)
	}
	var n, marks int
	e = c.db.QueryRowContext(ctx, `SELECT COUNT(*),(SELECT COUNT(*) FROM fc_return_checkpoint WHERE tenant=?) FROM budget_lease l JOIN budget_account a USING(tenant_id,line_item_id,budget_scope,period_start) WHERE tenant_id=? AND l.held_micros=100 AND l.runtime_install_attempted=1 AND a.leased_micros=100 AND a.spent_micros=0`, r.Tenant[:], r.Tenant[:]).Scan(&n, &marks)
	if e != nil || n != 2 || marks != records {
		t.Fatal(e, n, marks)
	}
}

func installPinned(t *testing.T, c *coordinator, r Request, id string) {
	ctx := t.Context()
	tenant, line := r.Tenant[:], r.Limits[0].Resource[:]
	execLive(t, c.db, "INSERT INTO tenant(tenant_id,display_name,status,default_currency,created_at,updated_at,version) VALUES(?,'synthetic','active','USD',NOW(),NOW(),1)", tenant)
	execLive(t, c.db, "INSERT INTO advertiser(tenant_id,advertiser_id,status,default_currency,version,updated_at) VALUES(?,?,'active','USD',1,NOW())", tenant, line)
	execLive(t, c.db, "INSERT INTO campaign(tenant_id,campaign_id,advertiser_id,status,starts_at,version,updated_at) VALUES(?,?,?,'active',NOW(),1,NOW())", tenant, line, line)
	execLive(t, c.db, `INSERT INTO line_item(tenant_id,line_item_id,campaign_id,status,currency,bid_cpm_micros,daily_budget_micros,lifetime_budget_micros,targeting_version,version,updated_at)
 VALUES(?,?,?,'active','USD',7,100,100,1,1,NOW())`, tenant, line, line)
	store, e := lease.NewSQLBudgetStore(c.db, fmt.Sprintf("%x", tenant))
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now().UTC()
	lineID := fmt.Sprintf("%x", line)
	for _, scope := range []string{"daily", "lifetime"} {
		if e = store.EnsureAccount(ctx, lineID, scope, now, "USD", 100); e != nil {
			t.Fatal(e)
		}
	}
	if e = c.budget.InstallDedicated(ctx, store, id); e != nil {
		t.Fatal(e)
	}
}

func TestReconcileCacheLoss(t *testing.T) {
	c, r, v := returnCase(t, true)
	ctx := t.Context()
	if !c.returnRisk(ctx, r, v, false) {
		t.Fatal("return")
	}
	id, e := preparedID(ctx, c.db, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	client := &valkey.Client{Address: os.Getenv("PAIR_VALKEY"), Password: os.Getenv("PAIR_PASSWORD"), Timeout: time.Second}
	defer func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	}()
	key := fmt.Sprintf("dsp:budget:runtime:{%x}:%s", r.Tenant, lease.SyntheticLeaseID(id, risks(r, 7)[1].ScopeID))
	if n, err := client.Do(ctx, "DEL", key); err != nil || fmt.Sprint(n) != "1" {
		t.Fatal(n, err)
	}
	if c.reconcile(ctx, r, v) || c.returnRisk(ctx, r, v, true) {
		t.Fatal("partial cache")
	}
	assertCold(t, c, r, v)
	if n, err := client.Do(ctx, "EXISTS", key); err != nil || fmt.Sprint(n) != "0" {
		t.Fatal("refilled", n, err)
	}
	assertPinned(t, budgetPair(t, liveDB(t), r, false), r, 0)
}

func assertCold(t *testing.T, c *coordinator, r Request, v permit) {
	ctx := t.Context()
	id, e := preparedID(ctx, c.db, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	fresh := budgetPair(t, liveDB(t), r, false)
	if fresh.reconcile(ctx, r, v) || fresh.returnRisk(ctx, r, v, true) || fresh.returnRisk(ctx, r, v, false) {
		t.Fatal("stale receipt")
	}
	if c.enterPrepared(ctx, r, v, 7) != observeOnly {
		t.Fatal("replay")
	}
	if _, err := c.budget.ReserveForBid(ctx, "stale-"+id, risks(r, 7), time.Now()); err == nil {
		t.Fatal("stale worker")
	}
	store, e := lease.NewSQLBudgetStore(fresh.db, fmt.Sprintf("%x", r.Tenant))
	if e != nil {
		t.Fatal(e)
	}
	if fresh.budget.InstallDedicated(ctx, store, id) == nil {
		t.Fatal("reinstalled")
	}
}

func restartCache(t *testing.T, c *coordinator, r Request, v permit) {
	path := os.Getenv("FREQUENCY_RESTART_SYNC")
	if path == "" {
		return
	}
	if err := os.WriteFile(path+".ready", []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if addr, err := os.ReadFile(path + ".addr"); err == nil {
			t.Setenv("PAIR_VALKEY", string(addr))
			client := &valkey.Client{Address: string(addr), Password: os.Getenv("PAIR_PASSWORD"), Timeout: time.Second}
			n, err := client.Do(t.Context(), "DBSIZE")
			if e := client.Close(); e != nil || err != nil || fmt.Sprint(n) != "3" {
				t.Fatal("restored cache", n, err, e)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("restart timeout")
		}
		time.Sleep(30 * time.Millisecond)
	}
	assertCold(t, c, r, v)
	assertPinned(t, budgetPair(t, liveDB(t), r, false), r, 1)
	t.Log("post-restart: immutable checkpoint, both grants pinned, no reissue")
}

func TestReconcileLostConfirmation(t *testing.T) {
	c, r, v := returnCase(t, true)
	ctx := t.Context()
	if !c.returnRisk(ctx, r, v, false) {
		t.Fatal("return")
	}
	var fired atomic.Bool
	fault := budgetPair(t, commitDB(t, true, &fired), r, false)
	if fault.reconcile(ctx, r, v) || !fired.Load() {
		t.Fatal("checkpoint confirmation")
	}
	waitForGuard(t, c.db, r)
	fresh := budgetPair(t, liveDB(t), r, false)
	assertPinned(t, fresh, r, 1)
	if !fresh.returnRisk(ctx, r, v, true) {
		t.Fatal("lost terminal")
	}
	balances(t, c, r, 100)
}
