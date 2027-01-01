//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

// The parent has waited for the sole bidder and billing worker to exit.
func retireTwenty(t *testing.T, pairs [20]*coordinator, req [20]Request, holds [20][32]byte) {
	supply := supplyDB(t)
	v := verifiedPermits(t, pairs[0].db, req, holds, true)
	lost := false
	for i, q := range req {
		c := pairs[i]
		r, f := terminalInputs(t, c, q, v[i], holds[i])
		var digest []byte
		var cutoff time.Time
		e := c.db.QueryRowContext(t.Context(), "SELECT terminal,not_before FROM fc_terminal_evidence WHERE tenant=? AND reservation=?", q.Tenant[:], r.ID).Scan(&digest, &cutoff)
		if e == nil {
			copy(f.Seal[:], digest)
		} else if e != sql.ErrNoRows {
			t.Fatal(e)
		}
		s := retireStore(t, c.db, q)
		if e == nil {
			rejectUnsafeStop(t, s, c, r, f)
		}
		bad := f
		bad.Generation++
		if _, err := s.StopDedicated(t.Context(), c.reader, supply, r, bad); err == nil {
			t.Fatal("wrong generation")
		}
		stop, err := s.StopDedicated(t.Context(), c.reader, supply, r, f)
		if e == sql.ErrNoRows {
			if err == nil {
				t.Fatal("unknown admitted")
			}
			continue
		}
		if err != nil {
			t.Fatal("stop", i, err)
		}
		staleWorker(t, c, r)
		if s.RetireDedicated(t.Context(), stop, cutoff.Add(-time.Microsecond)) == nil {
			t.Fatal("early")
		}
		if !lost {
			lost = true
			rollbackRetirement(t, s, c.db, stop, cutoff)
			loseRetirementOK(t, q, stop, cutoff)
		} else if err = s.RetireDedicated(t.Context(), stop, cutoff); err != nil {
			t.Fatal("retire", i, err)
		}
		reader := retireStore(t, bridgeDB(t), q)
		for range 2 {
			if !reader.DedicatedRetired(t.Context(), stop) {
				t.Fatal("receipt", i)
			}
		}
	}
}

func staleWorker(t *testing.T, c *coordinator, r lease.Reservation) {
	grants := map[string]lease.LeaseGrant{}
	for _, d := range r.Demands {
		grants[d.ScopeID] = lease.LeaseGrant{ScopeID: d.ScopeID, LeaseID: r.LeaseIDs[d.ScopeID]}
	}
	if _, e := c.reader.Reserve(t.Context(), "stale-"+r.ID, r.Demands, grants, time.Now().Add(time.Minute)); e == nil {
		t.Fatal("stale grant")
	}
}
func retireStore(t *testing.T, db *sql.DB, q Request) *lease.SQLBudgetStore {
	s, e := lease.NewSQLBudgetStore(db, fmt.Sprintf("%x", q.Tenant))
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func loseRetirementOK(t *testing.T, q Request, stop lease.DedicatedStop, cutoff time.Time) {
	var fired atomic.Bool
	cfg := mysql.NewConfig()
	cfg.ParseTime = true
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = "inbox", os.Getenv("INBOX_PASSWORD"), "tcp", os.Getenv("INBOX_SQL"), "inbox"
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, e := (&net.Dialer{}).DialContext(ctx, network, addr)
		if e != nil {
			return nil, e
		}
		return &lostCommit{Conn: conn, after: true, fired: &fired, skip: new(atomic.Int32)}, nil
	}
	connector, e := mysql.NewConnector(cfg)
	if e != nil {
		t.Fatal(e)
	}
	db := sql.OpenDB(connector)
	err := retireStore(t, db, q).RetireDedicated(t.Context(), stop, cutoff)
	if db.Close() != nil || !fired.Load() || err == nil {
		t.Fatal("missing COMMIT fault", err)
	}
}

func rejectUnsafeStop(t *testing.T, s *lease.SQLBudgetStore, c *coordinator, r lease.Reservation, f lease.ReturnFence) {
	if _, e := s.StopDedicated(t.Context(), c.reader, nil, r, f); e == nil {
		t.Fatal("nil source")
	}
	dead := supplyDB(t)
	if err := dead.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := s.StopDedicated(ctx, c.reader, dead, r, f); e == nil {
		t.Fatal("cancelled")
	}
	bad := f
	bad.Ticket[0] ^= 1
	if _, e := s.StopDedicated(t.Context(), c.reader, dead, r, bad); !errors.Is(e, lease.ErrInvalidLease) {
		t.Fatal("ticket", e)
	}
	if _, e := s.StopDedicated(t.Context(), c.reader, dead, r, f); !errors.Is(e, lease.ErrRuntimePending) {
		t.Fatal("missing source", e)
	}
}

func rollbackRetirement(t *testing.T, s *lease.SQLBudgetStore, db *sql.DB, stop lease.DedicatedStop, cutoff time.Time) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.RetireDedicated(ctx, stop, cutoff) == nil {
		t.Fatal("cancelled retirement")
	}
	if _, e := db.ExecContext(t.Context(), `CREATE TRIGGER fc_reject_retirement BEFORE UPDATE ON budget_lease FOR EACH ROW BEGIN IF NEW.status='expired' AND OLD.budget_scope='lifetime' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test rollback'; END IF; END`); e != nil {
		t.Fatal(e)
	}
	if s.RetireDedicated(t.Context(), stop, cutoff) == nil || s.DedicatedRetired(t.Context(), stop) {
		t.Fatal("partial retirement")
	}
	if _, e := db.ExecContext(t.Context(), "DROP TRIGGER fc_reject_retirement"); e != nil {
		t.Fatal(e)
	}
}
