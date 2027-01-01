//go:build frequencylive && consentlive && frequencybridge

package frequency

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// The isolated seat has a synthetic pseudonym pinned before registration.
// No DMP subject, key, permission or callback supplied by the requester.
func bridgePlan(t *testing.T, db *sql.DB, mode string) (Request, [32]byte) {
	t.Helper()
	r := request()
	at, err := strconv.ParseInt(os.Getenv("PLAN_SECOND"), 10, 64)
	if err != nil {
		t.Fatal("missing plan clock")
	}
	r.Earliest = time.Unix(at, 0).UTC()
	r.Deadline = r.Earliest.Add(time.Minute)
	r.Skew = time.Second
	// Fixed test-only seat projections. No subject supplied by the caller.
	ref := "484e4869776f38bad5fa2082f5a6e714fbf161e9c2c0db9a2873b1ad20356d6e"
	if prefix, action, ok := strings.Cut(mode, "-"); ok {
		mode = action
		switch prefix {
		case "refused":
			r.Tenant[0] = 2
			ref = "b36afd8c3e277528cd21f2c2593e2bc701062a98d5015ca1d16e1462b9e2b317"
		case "withdrawn":
			r.Tenant[0] = 3
			ref = "dcbb9ed53d61a7e68e42b4a7d6a4ef30f6bcd83a2baaf82904f3e983c155b4b5"
		default:
			t.Fatal("unconfigured profile")
		}
	}
	if _, err = hex.Decode(r.Subject[:], []byte(ref)); err != nil {
		t.Fatal(err)
	}
	if mode == "plan" {
		r, err = prepare(t.Context(), db, r, 7)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		id, e := preparedID(t.Context(), db, r, 7)
		if e != nil {
			t.Fatal(e)
		}
		r = withBudgetID(r, id, 7)
	}
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	return r, receiptID(r, p)
}

func bridgeDB(t *testing.T) *sql.DB {
	t.Helper()
	c := mysql.NewConfig()
	c.ParseTime = true
	c.User, c.Passwd, c.Net, c.Addr, c.DBName = "inbox", os.Getenv("INBOX_PASSWORD"), "tcp", os.Getenv("INBOX_SQL"), "inbox"
	if c.Passwd == "" || !strings.HasPrefix(c.Addr, "127.0.0.1:") || os.Getenv("CONSENT_PASSWORD") != "" {
		t.Fatal("isolated DSP required")
	}
	db, err := sql.Open("mysql", c.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := db.Close(); e != nil {
			t.Error(e)
		}
	})
	return db
}

func TestFrequencyBridge(t *testing.T) {
	mode := os.Getenv("PLAN_ACTION")
	db := bridgeDB(t)
	r, hold := bridgePlan(t, db, mode)
	if mode == "plan" {
		if err := json.NewEncoder(os.Stdout).Encode(hold); err != nil {
			t.Fatal(err)
		}
		return
	}
	v := bridgePermit(t, db, r, hold)
	phase := "held"
	switch mode {
	case "reserve":
		bridgeGuard(t, db, r)
		countRows(t, db, r, 0, 0)
		permitRow(t, db, r, v, false, false)
		reserveBudgetPair(t, db, r, v)
	case "observe":
		observePair(t, db, r, v)
	case "history":
		history(t, db, r, v, hold)
		phase = "committed"
	case "closed":
		observePair(t, db, r, v)
		phase = "committed"
		permitRow(t, db, r, v, true, true)
	default:
		t.Fatal("missing action")
	}
	verifyRetained(t, db, r, phase)
	if err := json.NewEncoder(os.Stdout).Encode(hold); err != nil {
		t.Fatal(err)
	}
}
func verifyRetained(t *testing.T, db *sql.DB, r Request, want string) {
	t.Helper()
	ctx := t.Context()
	if want == "committed" {
		plan, err := Build(r)
		if err != nil {
			t.Fatal(err)
		}
		id := receiptID(r, plan)
		var n int
		err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_hold WHERE tenant=? AND opportunity=? AND receipt=? AND phase='committed'", r.Tenant[:], r.Opportunity[:], id[:]).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal("original commit missing", err)
		}
	} else if phase, e := inspect(ctx, db, r); e != nil || phase != want {
		t.Fatal("missing original hold", phase, e)
	}
	p, e := Build(r)
	if e != nil {
		t.Fatal(e)
	}
	countRows(t, db, r, 1, len(p.holds))
}

func bridgePermit(t *testing.T, db *sql.DB, r Request, hold [32]byte) permit {
	t.Helper()
	return readBridgePermit(t, db, r, hold, os.Getenv("PLAN_TICKET"))
}
func readBridgePermit(t *testing.T, db *sql.DB, r Request, hold [32]byte, id string) permit {
	t.Helper()
	ctx := t.Context()
	var v permit
	if _, e := hex.Decode(v.ticket[:], []byte(id)); e != nil || len(id) != 64 {
		t.Fatal("ticket")
	}
	var binding []byte
	if e := db.QueryRowContext(ctx, "SELECT request_binding FROM frequency_inbox WHERE tenant=? AND ticket=? AND received=1 AND hold_digest=?", fmt.Sprintf("%x", r.Tenant), id, hold[:]).Scan(&binding); e != nil || len(binding) != 32 {
		t.Fatal("missing authenticated receipt", e)
	}
	copy(v.binding[:], binding)
	return v
}

func reserveBudgetPair(t *testing.T, db *sql.DB, r Request, v permit) {
	t.Helper()
	ctx := t.Context()
	c := budgetPair(t, db, r, true)
	bad := v
	bad.binding[0]++
	if c.enterPrepared(ctx, r, bad, 7) != observeOnly {
		t.Fatal("wrong binding")
	}
	balances(t, c, r, 100)
	if c.enterPrepared(ctx, r, v, 7) != dualReady {
		t.Fatal("missing dual admission")
	}
	if c.enterPrepared(ctx, r, v, 7) != observeOnly || c.enterPrepared(ctx, opportunity(r, 42), v, 7) != observeOnly {
		t.Fatal("duplicate admission")
	}
	if _, e := v.reserve(ctx, db, r, r.Earliest); e == nil {
		t.Fatal("replay")
	}
	if _, e := v.reserve(ctx, db, opportunity(r, 42), r.Earliest); e == nil {
		t.Fatal("new opportunity")
	}
	permitRow(t, db, r, v, true, false)
	balances(t, c, r, 93)
}

func observePair(t *testing.T, db *sql.DB, r Request, v permit) {
	t.Helper()
	ctx := t.Context()
	c := budgetPair(t, db, r, false)
	if !c.observed(ctx, r, v, 7) || c.review(ctx, r, 7) != observeOnly {
		t.Fatal("missing or reauthorized receipt")
	}
	for _, d := range risks(r, 7) {
		amount, err := c.reader.ScopeAvailable(ctx, d.ScopeID, "test-"+d.ScopeID)
		if err != nil || amount != 93 {
			t.Fatal("budget changed", amount, err)
		}
	}
}

func bridgeGuard(t *testing.T, db *sql.DB, r Request) {
	cfg := configHash(r)
	limits, e := json.Marshal(r.Limits)
	if e != nil {
		t.Fatal(e)
	}
	execLive(t, db, "INSERT INTO fc_guard(tenant,subject_ref,gen,policy_ver,config_hash,limits_json) VALUES(?,?,?,?,?,?)", r.Tenant[:], r.Subject[:], r.Generation, r.PolicyVersion, cfg[:], limits)
}
