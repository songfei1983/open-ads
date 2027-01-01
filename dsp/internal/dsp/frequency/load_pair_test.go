//go:build loadpair && frequencylive && budgetpair

package frequency

import (
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/loadcheck"
)

type preparedLoad struct {
	c     *coordinator
	q     Request
	token permit
}

// Each tenant gets separate synthetic budget grants. The control and hot
// variants never share writable state, reservation IDs or consent receipts.
func prepareLoad(t *testing.T, db *sql.DB, hot bool, at time.Time, tenants int) []preparedLoad {
	t.Helper()
	all := make([]preparedLoad, tenants*10)
	for i := range tenants {
		r := budgetRequest(t, db)
		r.Earliest = at
		r.Deadline = at.Add(time.Minute)
		c := budgetPair(t, db, r, true)
		if hot {
			h, e := rebuildHot(t.Context(), db, hotClient(t), r, time.Now().UTC())
			if e != nil {
				t.Fatal(e)
			}
			c.hot = &h
		}
		for j := range 10 {
			q := opportunity(r, byte(j+1))
			q.Auction[0] = byte(j + 1)
			plan, e := prepare(t.Context(), db, q, 7)
			if e != nil {
				t.Fatal(e)
			}
			all[j*tenants+i] = preparedLoad{c, plan, permitFixture(t, db, plan)}
		}
	}
	return all
}

func checkLoad(t *testing.T, all []preparedLoad, got []admissionStep) {
	t.Helper()
	n := len(all) / 10
	for i := range all {
		want := compensationCandidate
		if i < 3*n {
			want = dualReady
		}
		if got[i] != want {
			t.Fatalf("slot=%d got=%v want=%v", i, got[i], want)
		}
	}
	for _, x := range all[:n] {
		var ready, sealed, pending int
		err := x.c.db.QueryRowContext(t.Context(), `SELECT SUM(phase='ready'),SUM(phase='sealed' AND seal IS NOT NULL),SUM(phase='pending')
 FROM fc_attempt WHERE tenant=? AND risk=7 AND receipt IS NOT NULL`, x.q.Tenant[:]).Scan(&ready, &sealed, &pending)
		if err != nil || ready != 3 || sealed != 7 || pending != 0 {
			t.Fatal("attempts", ready, sealed, pending, err)
		}
		plan, e := Build(x.q)
		if e != nil {
			t.Fatal(e)
		}
		countRows(t, x.c.db, x.q, 3, 3*len(plan.holds))
		balances(t, x.c, x.q, 30)
	}
}

func measureAdmission(t *testing.T, hot bool, at time.Time) {
	db := liveDB(t)
	db.SetMaxOpenConns(4)
	run := func(group int) loadcheck.Samples {
		all := prepareLoad(t, db, hot, at, group)
		got := make([]admissionStep, len(all))
		timing := loadcheck.Run(len(all), func(i int) {
			x := all[i]
			got[i] = x.c.enterPrepared(t.Context(), x.q, x.token, 7)
		})
		checkLoad(t, all, got)
		return timing
	}
	run(4)
	s := run(20)
	t.Logf("admission hot=%t sent=%d valid=%d failures=0 ready=60 sealed_cap=140 unknown=0 operation_us=%s scheduled_us=%s wall=%v", hot, len(s.Service), len(s.Service), loadcheck.Summary(s.Service), loadcheck.Summary(s.Elapsed), s.Wall)
}

func TestAdmissionLoadPair(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second).Add(2 * time.Minute)
	for _, hot := range []bool{false, true, true, false} {
		name := "sql"
		if hot {
			name = "hot"
		}
		t.Run(name, func(t *testing.T) { measureAdmission(t, hot, at) })
	}
}

func TestUnknownLoadPair(t *testing.T) {
	for _, hot := range []bool{false, true} {
		db := liveDB(t)
		q := prepareLoad(t, db, hot, time.Now().UTC().Add(time.Minute), 1)[0]
		var fired atomic.Bool
		worker := *q.c
		worker.db = commitDB(t, true, &fired)
		ctx := t.Context()
		if worker.enterPrepared(ctx, q.q, q.token, 7) != observeOnly || !fired.Load() {
			t.Fatal("missing unknown")
		}
		if !q.c.observed(ctx, q.q, q.token, 7) || q.c.review(ctx, q.q, 7) != observeOnly {
			t.Fatal("unknown treated as refusal")
		}
		balances(t, q.c, q.q, 93)
		var issued int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_issue WHERE tenant=?", q.q.Tenant[:]).Scan(&issued); err != nil || issued != 0 {
			t.Fatal("issue after unknown", issued, err)
		}
		t.Logf("fault hot=%t sent=1 unknown=1 sealed_cap=0 lookup=ready issue=0", hot)
	}
}
