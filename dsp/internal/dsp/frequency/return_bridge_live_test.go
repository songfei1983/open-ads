//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

func TestReturnBridge(t *testing.T) {
	action := os.Getenv("PLAN_ACTION")
	db := bridgeDB(t)
	r, hold := bridgePlan(t, db, action)
	if action == "withdrawn-plan" {
		provisionPair(t, budgetPair(t, db, r, false), r)
	} else if !strings.HasSuffix(action, "-plan") {
		v := bridgePermit(t, db, r, hold)
		c := budgetPair(t, db, r, false)
		switch action {
		case "refused-reserve":
			refuseFull(t, c, r, v)
		case "refused-closed":
			checkClosedReturn(t, c, r, v)
		case "withdrawn-closed":
			checkWithdrawn(t, c, r, v)
		default:
			t.Fatal("unknown return action")
		}
	}
	if e := json.NewEncoder(os.Stdout).Encode(hold); e != nil {
		t.Fatal(e)
	}
}

func provisionPair(t *testing.T, c *coordinator, r Request) {
	bridgeGuard(t, c.db, r)
	id, e := preparedID(t.Context(), c.db, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	installPinned(t, c, r, id)
	balances(t, c, r, 100)
}

func refuseFull(t *testing.T, c *coordinator, r Request, v permit) {
	ctx := t.Context()
	provisionPair(t, c, r)
	// Three synthetic prior holds occupy the real SQL guard. The fourth
	// opportunity alone uses this authenticated, one-shot ticket.
	for i := byte(10); i < 13; i++ {
		book(t, c.db, opportunity(r, i))
	}
	permitRow(t, c.db, r, v, false, false)
	if c.enterPrepared(ctx, r, v, 7) != compensationCandidate || c.observed(ctx, r, v, 7) {
		t.Fatal("capacity not sealed")
	}
	balances(t, c, r, 93)
	permitRow(t, c.db, r, v, true, false)
	bad := v
	bad.ticket[0]++
	if c.returnRisk(ctx, r, bad, false) || c.returnRisk(ctx, badTenant(r), v, false) || c.returnRisk(ctx, opportunity(r, 44), v, false) || c.reconcile(ctx, r, v) {
		t.Fatal("wrong or open receipt")
	}
	loseReturn(t, c, r, v)
	balances(t, c, r, 100)
}

func checkClosedReturn(t *testing.T, c *coordinator, r Request, v permit) {
	ctx := t.Context()
	permitRow(t, c.db, r, v, true, true)
	if !c.returnRisk(ctx, r, v, true) || !c.reconcile(ctx, r, v) || c.reconcile(ctx, r, v) {
		t.Fatal("checkpoint")
	}
	if c.enterPrepared(ctx, r, v, 7) != observeOnly || c.returnRisk(ctx, r, v, false) {
		t.Fatal("reissue")
	}
	assertPinned(t, c, r, 1)
	execLive(t, c.db, "UPDATE fc_guard SET gen=gen+1 WHERE tenant=?", r.Tenant[:])
	if c.returnRisk(ctx, r, v, true) {
		t.Fatal("old generation")
	}
}

func checkWithdrawn(t *testing.T, c *coordinator, r Request, v permit) {
	ctx := t.Context()
	permitRow(t, c.db, r, v, false, true)
	if c.enterPrepared(ctx, r, v, 7) != observeOnly || c.review(ctx, r, 7) != observeOnly || c.returnRisk(ctx, r, v, false) || c.reconcile(ctx, r, v) {
		t.Fatal("withdrawal treated as refusal")
	}
	id, e := preparedID(ctx, c.db, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	for _, d := range risks(r, 7) {
		amount, err := c.reader.ScopeAvailable(ctx, d.ScopeID, lease.SyntheticLeaseID(id, d.ScopeID))
		if err != nil || amount != 100 {
			t.Fatal("withdrawn debit", err)
		}
	}
	var n int
	if err := c.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_attempt WHERE tenant=?", r.Tenant[:]).Scan(&n); err != nil || n != 0 {
		t.Fatal("withdrawn attempt", err)
	}
	countRows(t, c.db, r, 0, 0)
	assertPinned(t, c, r, 0)
}
