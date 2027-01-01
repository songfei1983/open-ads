//go:build frequencylive && budgetpair

package frequency

import (
	"database/sql"
	"sync/atomic"
	"testing"
)

func TestIssueFence(t *testing.T) {
	for _, mode := range []string{"fresh", "already-ready", "unknown", "issue-lost", "blocked", "revoked", "frozen"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db := liveDB(t)
			q, e := prepare(ctx, db, budgetRequest(t, db), 7)
			if e != nil {
				t.Fatal(e)
			}
			v := permitFixture(t, db, q)
			c := budgetPair(t, db, q, true)
			if _, _, digest := c.issueReceipt(ctx, q, "missing", c.demands(q, 7)); digest != ([32]byte{}) {
				t.Fatal("missing budget")
			}
			var fired atomic.Bool
			switch mode {
			case "already-ready":
				if c.enterPrepared(ctx, q, v, 7) != dualReady {
					t.Fatal("setup")
				}
			case "issue-lost":
				c.db = commitAfterDB(t, true, &fired, 1)
			case "unknown":
				c.db = commitDB(t, true, &fired)
			case "revoked", "frozen":
				change := "UPDATE frequency_inbox SET closed=1 WHERE ticket=LOWER(HEX(NEW.ticket))"
				if mode == "frozen" {
					change = "UPDATE fc_guard SET frozen=1 WHERE tenant=NEW.tenant"
				}
				execLive(t, db, "CREATE TRIGGER stop_issue AFTER UPDATE ON fc_attempt FOR EACH ROW BEGIN IF NEW.phase='ready' THEN "+change+"; END IF; END")
				defer execLive(t, db, "DROP TRIGGER stop_issue")
			case "blocked":
				execLive(t, db, "CREATE TRIGGER reject_issue BEFORE INSERT ON fc_issue FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='issue failure'")
				defer execLive(t, db, "DROP TRIGGER reject_issue")
			}
			want := c.demands(q, 7)
			if _, e = c.issue(ctx, q, v, [32]byte{}, want); e == nil {
				t.Fatal("empty request")
			}
			res, e := c.issue(ctx, q, v, [32]byte{1}, want)
			checkAuthorization(t, mode, e, res.ID, fired.Load())
			c.db = db
			if _, e = c.issue(ctx, q, v, [32]byte{1}, want); e == nil {
				t.Fatal("reissued")
			}
			assertIssueRows(t, db, q, issued(mode))
			balances(t, c, q, 93)
		})
	}
}

func assertIssueRows(t *testing.T, db *sql.DB, q Request, want bool) {
	var n int
	if e := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM fc_issue WHERE tenant=?", q.Tenant[:]).Scan(&n); e != nil || n != map[bool]int{true: 1}[want] {
		t.Fatal(n, e)
	}
}

func lostAck(mode string) bool { return mode == "unknown" || mode == "issue-lost" }
func issued(mode string) bool  { return mode == "fresh" || mode == "issue-lost" }

func checkAuthorization(t *testing.T, mode string, e error, id string, fired bool) {
	if (e == nil) != (mode == "fresh") || (id != "") != (mode == "fresh") || fired != lostAck(mode) {
		t.Fatal("incorrect authorization", e)
	}
}
