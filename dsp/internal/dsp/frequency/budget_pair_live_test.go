//go:build frequencylive && (budgetpair || frequencybridge)

package frequency

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func budgetPair(t *testing.T, db *sql.DB, r Request, install bool) *coordinator {
	t.Helper()
	client := &valkey.Client{Address: os.Getenv("PAIR_VALKEY"), Password: os.Getenv("PAIR_PASSWORD"), Timeout: time.Second}
	if !strings.HasPrefix(client.Address, "127.0.0.1:") || client.Password == "" {
		t.Fatal("isolated Valkey required")
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	c, err := newCoordinator(db, client, r.Tenant)
	if err != nil {
		t.Fatal(err)
	}
	if install {
		for _, d := range risks(r, 7) {
			err = c.budget.InstallLease(t.Context(), lease.LeaseGrant{ScopeID: d.ScopeID, LeaseID: "test-" + d.ScopeID, Available: 100, ExpiresAt: time.Now().Add(5 * time.Minute)})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	return c
}
func budgetRequest(t *testing.T, db *sql.DB) Request {
	r := seed(t, db, 90)
	r.Earliest = time.Now().UTC().Truncate(time.Second).Add(30 * time.Second)
	r.Deadline = r.Earliest.Add(time.Minute)
	return r
}
func balances(t *testing.T, c *coordinator, r Request, want int64) {
	t.Helper()
	for _, d := range risks(r, 7) {
		v, e := c.budget.AvailableForBid(t.Context(), d.ScopeID, time.Now())
		if e != nil || int64(v) != want {
			t.Fatal(v, e)
		}
	}
}
func TestBudgetPair(t *testing.T) {
	db := liveDB(t)
	r := budgetRequest(t, db)
	c := budgetPair(t, db, r, true)
	ctx := t.Context()
	p := permitFixture(t, db, r)
	if c.enter(ctx, r, p, 7) != dualReady {
		t.Fatal("fresh pair")
	}
	if c.enter(ctx, r, p, 7) != observeOnly || c.review(ctx, r, 7) != observeOnly {
		t.Fatal("replay granted")
	}
	permitRow(t, db, r, p, true, false)
	balances(t, c, r, 93)
	plan, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	countRows(t, db, r, 1, len(plan.holds))
}
func TestBudgetSeal(t *testing.T) {
	db := liveDB(t)
	r := budgetRequest(t, db)
	c := budgetPair(t, db, r, true)
	ctx := t.Context()
	for i := byte(10); i < 13; i++ {
		book(t, db, opportunity(r, i))
	}
	v := permitFixture(t, db, r)
	if c.enter(ctx, r, v, 7) != compensationCandidate {
		t.Fatal("capacity refusal not sealed")
	}
	if c.enter(ctx, r, v, 7) != observeOnly {
		t.Fatal("second attempt")
	}
	fresh := budgetPair(t, liveDB(t), r, false)
	if fresh.review(ctx, r, 7) != compensationCandidate {
		t.Fatal("missing seal")
	}
	if fresh.review(ctx, r, 8) != observeOnly {
		t.Fatal("wrong amount")
	}
	bad := r
	bad.Bid.Bid[0]++
	if fresh.review(ctx, bad, 7) != observeOnly {
		t.Fatal("wrong bid")
	}
	balances(t, c, r, 93)
	permitRow(t, db, r, v, true, false)
	plan, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	countRows(t, db, r, 3, 3*len(plan.holds))
	observeAttempt(t, r, compensationCandidate)
	if _, e := db.ExecContext(ctx, "UPDATE fc_attempt SET receipt=REPEAT('X',32) WHERE tenant=?", r.Tenant[:]); e == nil {
		t.Fatal("receipt rewritten")
	}
	fresh.reader = budgetPair(t, db, badTenant(r), false).reader
	if fresh.review(ctx, r, 7) != observeOnly {
		t.Fatal("conflict")
	}
}
func TestBudgetPending(t *testing.T) {
	db := liveDB(t)
	r := budgetRequest(t, db)
	c := budgetPair(t, db, r, true)
	ctx := t.Context()
	v := permitFixture(t, db, r)
	execLive(t, db, closeSQL, fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket))
	first := c.enter(ctx, r, v, 7)
	if first != observeOnly || c.enter(ctx, r, v, 7) != observeOnly || c.review(ctx, r, 7) != observeOnly {
		t.Fatal("unproven refusal")
	}
	balances(t, c, r, 93)
	countRows(t, db, r, 0, 0)
}

func badTenant(r Request) Request { r.Tenant[0]++; return r }

func observeAttempt(t *testing.T, r Request, want admissionStep) {
	t.Helper()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(r)
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestBudgetRecovery$", "-test.v")
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "FREQUENCY_DSN=" + os.Getenv("FREQUENCY_READ_DSN"), "PAIR_VALKEY=" + os.Getenv("PAIR_VALKEY"), "PAIR_PASSWORD=" + os.Getenv("PAIR_PASSWORD"), fmt.Sprintf("OBSERVE_ATTEMPT=%d", want)}
	out, e := cmd.CombinedOutput()
	if e != nil || !bytes.Contains(out, []byte("verified recovery")) {
		t.Fatal("read-only recovery", e)
	}
}

func TestBudgetRecovery(t *testing.T) {
	if want := os.Getenv("OBSERVE_ATTEMPT"); want != "" {
		var r Request
		if e := json.NewDecoder(os.Stdin).Decode(&r); e != nil {
			t.Fatal(e)
		}
		db := liveDB(t)
		var who string
		if e := db.QueryRowContext(t.Context(), "SELECT CURRENT_USER()").Scan(&who); e != nil || who != "observer@%" {
			t.Fatal("observer required")
		}
		c := budgetPair(t, db, r, false)
		if fmt.Sprint(c.review(t.Context(), r, 7)) != want {
			t.Fatal("unexpected action")
		}
		t.Log("verified recovery")
		return
	}
	for _, after := range []bool{false, true} {
		db := liveDB(t)
		r := budgetRequest(t, db)
		v := permitFixture(t, db, r)
		var fired atomic.Bool
		c := budgetPair(t, commitDB(t, after, &fired), r, true)
		if c.enter(t.Context(), r, v, 7) != observeOnly || !fired.Load() {
			t.Fatal("lost commit authorized")
		}
		waitForGuard(t, db, r)
		observeAttempt(t, r, observeOnly)
		permitRow(t, db, r, v, after, false)
		n := 0
		if after {
			n = 1
		}
		p, e := Build(r)
		if e != nil {
			t.Fatal(e)
		}
		countRows(t, db, r, n, n*len(p.holds))
		balances(t, c, r, 93)
	}
}

func TestBudgetInvalid(t *testing.T) {
	ctx := t.Context()
	db := liveDB(t)
	r := budgetRequest(t, db)
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, true)
	if _, e := newCoordinator(db, nil, r.Tenant); e == nil {
		t.Fatal("missing client")
	}
	bad := r
	bad.Limits = bad.Limits[1:]
	if c.enter(ctx, bad, v, 7) != observeOnly || c.review(ctx, bad, 7) != observeOnly {
		t.Fatal("line missing")
	}
	if c.enter(ctx, badTenant(r), v, 7) != observeOnly || c.enter(ctx, r, v, 101) != observeOnly {
		t.Fatal("insufficient")
	}
	countRows(t, db, r, 0, 0)
	permitRow(t, db, r, v, false, false)
	balances(t, c, r, 100)
	k, ok := c.key(r, 7)
	if !ok {
		t.Fatal("key")
	}
	k.reservation = "reserved"
	want := risks(r, 7)
	res := lease.Reservation{ID: k.reservation, Demands: want, LeaseIDs: map[string]string{want[0].ScopeID: "x", want[1].ScopeID: ""}}
	if receiptHash(k, res, want) != ([32]byte{}) {
		t.Fatal("empty lease")
	}
	res.Outcome = lease.OutcomeBillable
	if receiptHash(k, res, want) != ([32]byte{}) {
		t.Fatal("terminal receipt")
	}
}

func TestBudgetRace(t *testing.T) {
	db := liveDB(t)
	r := budgetRequest(t, db)
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, true)
	other := *c
	other.db = liveDB(t)
	ctx := t.Context()
	results := make(chan admissionStep, 2)
	start := make(chan struct{})
	for _, a := range []*coordinator{c, &other} {
		go func() { <-start; results <- a.enter(ctx, r, v, 7) }()
	}
	close(start)
	first, second := <-results, <-results
	if min(first, second) != observeOnly || max(first, second) != dualReady {
		t.Fatal("not one ready", first, second)
	}
	balances(t, c, r, 93)
	permitRow(t, db, r, v, true, false)
}

func TestBudgetSealRollback(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r := budgetRequest(t, db)
	c := budgetPair(t, db, r, true)
	for i := byte(10); i < 13; i++ {
		book(t, db, opportunity(r, i))
	}
	v := permitFixture(t, db, r)
	execLive(t, db, fmt.Sprintf("CREATE TRIGGER fail_seal BEFORE UPDATE ON fc_attempt FOR EACH ROW BEGIN IF NEW.tenant=UNHEX('%x') AND NEW.phase='sealed' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='fault'; END IF; END", r.Tenant))
	defer execLive(t, db, "DROP TRIGGER fail_seal")
	if c.enter(ctx, r, v, 7) != observeOnly || c.review(ctx, r, 7) != observeOnly {
		t.Fatal("failed seal authorized")
	}
	permitRow(t, db, r, v, false, false)
	balances(t, c, r, 93)
	var pending int
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_attempt WHERE tenant=? AND receipt IS NOT NULL AND seal IS NULL AND phase='pending'", r.Tenant[:]).Scan(&pending)
	if err != nil || pending != 1 {
		t.Fatal("lost pending attempt", err)
	}
}

// Legacy standalone fixtures only.
// Never let an external caller pick an already-booked reservation ID.
// The durable unique insert precedes any remote operation, including retries.
func (c *coordinator) enter(ctx context.Context, r Request, v permit, risk domain.Micros) admissionStep {
	k, ok := c.key(r, risk)
	if !ok || v.ticket == ([32]byte{}) || v.binding == ([32]byte{}) || !time.Now().Before(r.Earliest) {
		return observeOnly
	}
	k.reservation = "res-" + rand.Text()
	_, err := c.db.ExecContext(ctx, `INSERT INTO fc_attempt
(tenant,opportunity,auction,imp,bid,reservation,hold_digest,ticket,risk)
VALUES(?,?,?,?,?,?,?,?,?)`, r.Tenant[:], r.Opportunity[:], r.Auction[:], r.Imp[:], r.Bid.Bid[:], k.reservation, k.hold[:], v.ticket[:], risk)
	if err != nil {
		return observeOnly
	}
	return c.enterClaimed(ctx, r, v, risk, k)
}
