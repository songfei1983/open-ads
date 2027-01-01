//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Pin a synthetic seat projection independently of every disclosure. Only
// precomputed plan receipts travel back to the grant assembly.
type batchResult struct {
	Holds [20][32]byte
	Pins  map[string]registration
}

func twentyBase(t *testing.T) Request {
	at, e := strconv.ParseInt(os.Getenv("PLAN_SECOND"), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	r := request()
	r.Tenant = ID{4}
	if _, e = hex.Decode(r.Subject[:], []byte("259b24a91b2684b9da7792a762cf1f84a58380e0fb1e02c10f86d49c5c8331fe")); e != nil {
		t.Fatal(e)
	}
	r.Earliest = time.Unix(at, 0).UTC()
	r.Deadline = r.Earliest.Add(time.Minute)
	r.Limits = []Limit{{Advertiser, ID{9}, 4}, {Campaign, ID{10}, 3}}
	return r
}

func TestFrequencyTwentyBridge(t *testing.T) {
	r := twentyBase(t)
	mode := os.Getenv("PLAN_ACTION")
	db := bridgeDB(t)
	var pairs [20]*coordinator
	pools := [2]*sql.DB{db, bridgeDB(t)}
	if mode == "plan" {
		installCampaign(t, db, r)
	}
	var holds [20][32]byte
	var req [20]Request
	for i := range req {
		q := opportunity(r, byte(i+1))
		q.Auction[0] = byte(i + 1)
		c := budgetPair(t, pools[i%2], q, false)
		c.dedicatedLine = ID{byte(i + 1), 4}
		pairs[i] = c
		if mode == "plan" {
			q = planDedicated(t, c, q)
		} else {
			id, err := preparedID(t.Context(), db, q, 7)
			if err != nil {
				t.Fatal(err)
			}
			q = withBudgetID(q, id, 7)
		}
		req[i] = q
		p, err := Build(q)
		if err != nil {
			t.Fatal(err)
		}
		holds[i] = receiptID(q, p)
	}

	var pins map[string]registration
	switch mode {
	case "retire":
		retireTwenty(t, pairs, req, holds)
	case "billing":
		billWinners(t, pairs, req, holds)
	case "plan":
	case "reserve", "closed":
		pins = verifyTwenty(t, pairs, req, holds, mode == "closed")
		if mode == "closed" {
			consumeHistory(t, db, req)
		}
	default:
		t.Fatal("bad mode")
	}
	if e := json.NewEncoder(os.Stdout).Encode(batchResult{holds, pins}); e != nil {
		t.Fatal(e)
	}
}

func verifyTwenty(t *testing.T, pairs [20]*coordinator, req [20]Request, holds [20][32]byte, closed bool) map[string]registration {
	var pins map[string]registration
	ctx := t.Context()
	db := pairs[0].db
	permits := verifiedPermits(t, db, req, holds, closed)
	if !closed {
		bridgeGuard(t, db, req[0])
		view, err := rebuildHot(ctx, db, hotClient(t), req[0], time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		for i, q := range req {
			pairs[i].hot = &view
			installTwenty(t, pairs[i], q)
		}
		countRows(t, db, req[0], 0, 0)
		if pairs[0].enterPrepared(ctx, req[1], permits[1], 7) != observeOnly || pairs[0].enterPrepared(ctx, req[0], permits[1], 7) != observeOnly {
			t.Fatal("swapped line/ticket")
		}
		countRows(t, db, req[0], 0, 0)
		pins = competeTwenty(t, pairs, req, permits)
		assertHotCounts(t, view, req[0])
	}
	used := 0
	for i, q := range req {
		var n int
		if e := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_hold WHERE tenant=? AND opportunity=?", q.Tenant[:], q.Opportunity[:]).Scan(&n); e != nil {
			t.Fatal(e)
		}
		if n == 1 {
			if phase, e := inspect(ctx, db, q); e != nil || phase != "held" {
				t.Fatal("hold mismatch", i, e)
			}
			used++
		}
		permitRow(t, db, q, permits[i], true, closed)
		verifyBudget(t, pairs[i], q, permits[i], n == 1, closed)
	}
	if used != 3 {
		t.Fatal("wrong occupancy", used)
	}
	p, e := Build(req[0])
	if e != nil {
		t.Fatal(e)
	}
	countRows(t, db, req[0], 3, 3*len(p.holds))
	return pins
}

func planDedicated(t *testing.T, c *coordinator, r Request) Request {
	ctx := t.Context()
	installCampaignLine(t, c, r)
	q, e := c.prepareLine(ctx, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	store, e := lease.NewSQLBudgetStore(c.db, fmt.Sprintf("%x", r.Tenant))
	if e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"daily", "lifetime"} {
		if e = store.EnsureAccount(ctx, fmt.Sprintf("%x", c.dedicatedLine), kind, time.Now().UTC(), "USD", 100); e != nil {
			t.Fatal(e)
		}
	}
	return q
}

// The reserver keeps its runtime grants in process. Install exactly once
// on the writer, never during plan creation or receipt observation.
func installTwenty(t *testing.T, c *coordinator, q Request) {
	ctx := t.Context()
	id, e := preparedID(ctx, c.db, q, 7)
	if e != nil {
		t.Fatal(e)
	}
	store, e := lease.NewSQLBudgetStore(c.db, fmt.Sprintf("%x", q.Tenant))
	if e != nil {
		t.Fatal(e)
	}
	if e = c.budget.InstallDedicated(ctx, store, id); e != nil {
		t.Fatal(e)
	}
	checkLeases(t, c, q, 100)
}

func verifyBudget(t *testing.T, c *coordinator, q Request, v permit, ready, closed bool) {
	ctx := t.Context()
	if c.enterPrepared(ctx, q, v, 7) != observeOnly || c.observed(ctx, q, v, 7) != ready {
		t.Fatal("reissued or mismatched")
	}
	if ready {
		if c.returnRisk(ctx, q, v, false) || c.reconcile(ctx, q, v) {
			t.Fatal("ready returned")
		}
		checkLeases(t, c, q, 93)
		return
	}
	if !closed {
		checkLeases(t, c, q, 93)
		if c.review(ctx, q, 7) != compensationCandidate || !c.returnRisk(ctx, q, v, false) {
			t.Fatal("not sealed or returned")
		}
	} else if !c.reconcile(ctx, q, v) || c.reconcile(ctx, q, v) {
		t.Fatal("checkpoint count")
	}
	if c.returnRisk(ctx, q, v, false) || !c.returnRisk(ctx, q, v, true) {
		t.Fatal("return replay or missing receipt")
	}
	checkLeases(t, c, q, 100)
}

func checkLeases(t *testing.T, c *coordinator, q Request, want int64) {
	ctx := t.Context()
	id, e := preparedID(ctx, c.db, q, 7)
	if e != nil {
		t.Fatal(e)
	}
	for _, d := range c.demands(q, 7) {
		lid := lease.SyntheticLeaseID(id, d.ScopeID)
		available, err := c.reader.ScopeAvailable(ctx, d.ScopeID, lid)
		if err != nil || int64(available) != want {
			t.Fatal("runtime balance", available, err)
		}
		var one int
		err = c.db.QueryRowContext(ctx, `SELECT 1 FROM budget_lease l JOIN budget_account a USING(tenant_id,line_item_id,budget_scope,period_start)
 WHERE tenant_id=? AND line_item_id=? AND l.lease_id=UNHEX(?) AND l.amount_micros=100 AND l.held_micros=100 AND l.runtime_install_attempted AND a.leased_micros=100 AND a.spent_micros=0`, q.Tenant[:], c.dedicatedLine[:], lid).Scan(&one)
		if err != nil {
			t.Fatal("missing pinned lease", err)
		}
	}
}

func verifiedPermits(t *testing.T, db *sql.DB, req [20]Request, holds [20][32]byte, closed bool) [20]permit {
	t.Helper()
	ctx := t.Context()
	tickets := strings.Split(os.Getenv("PLAN_TICKET"), ",")
	if len(tickets) != 20 {
		t.Fatal("incomplete pins")
	}
	var permits [20]permit
	for i, q := range req {
		v := readBridgePermit(t, db, q, holds[i], tickets[i])
		digest := v.digest(q.Subject)
		var ok bool
		e := db.QueryRowContext(ctx, `SELECT digest=? AND closed=? AND ((closed AND consumed) OR (consumed=0 AND until_us>UNIX_TIMESTAMP(UTC_TIMESTAMP(6))*1000000))
 FROM frequency_inbox WHERE tenant=? AND ticket=?`, digest[:], closed, fmt.Sprintf("%x", q.Tenant), tickets[i]).Scan(&ok)
		if e != nil || !ok {
			t.Fatal("unverified inbox", i, e)
		}
		permits[i] = v
	}
	return permits
}

func assertHotCounts(t *testing.T, h hotView, r Request) {
	p, e := Build(r)
	if e != nil {
		t.Fatal(e)
	}
	for _, a := range p.holds {
		key := windowField(a.Key)
		if got, err := h.cache.Do(t.Context(), "HGET", h.key, key); err != nil || got != "3" {
			t.Fatal("hot window", got, err)
		}
	}
}
