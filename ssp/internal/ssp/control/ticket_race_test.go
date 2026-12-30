//go:build qualitylive && inventorylive

package control

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

type reviewProbe struct {
	*inventoryProbe
	access *rbac.CampaignAccess
	id     quality.Ref
	cmd    quality.Transition
}

func seedReview(t *testing.T, n byte) *reviewProbe {
	t.Helper()
	p := probeInventory(t)
	p.a = rbac.ID{15: n}
	p.seed(t, p.a, "review")
	id := quality.Ref{51}
	adv := rbac.ID{22}
	inventorySQL(t, p.supply, "INSERT INTO synthetic_ticket SELECT tenant_id,?,property_id,publisher_id,?,'source',1,2,1 FROM property WHERE tenant_id=?", id[:], adv[:], p.a[:])
	return &reviewProbe{p, ticketSessions(t, p, id), id, quality.Transition{Version: 1, To: quality.Decided, Result: quality.Block, Key: quality.Ref{1}, Evidence: quality.Ref{2}}}
}

// The test owns the blocking row lock. Wait for the actual SQL statement,
// not an elapsed interval or a goroutine scheduling assumption.
func (p *reviewProbe) waitSQL(t *testing.T, prefix string, n int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		var count int
		err := p.supply.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE ID<>CONNECTION_ID() AND INFO LIKE ?", prefix+"%").Scan(&count)
		if err != nil {
			t.Fatal(prefix, err)
		}
		if count == n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (p *reviewProbe) hold(t *testing.T, query string) *sql.Tx {
	t.Helper()
	tx, err := p.supply.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Error(err)
		}
	})
	var v int
	if err := tx.QueryRowContext(t.Context(), query, p.a[:]).Scan(&v); err != nil || v != 1 {
		t.Fatal("lock", err)
	}
	return tx
}

func (p *reviewProbe) write(ctx context.Context, key byte) <-chan error {
	done := make(chan error, 1)
	cmd := p.cmd
	cmd.Key[0] = key
	go func() {
		v, err := quality.ApplyTicket(ctx, p.access, parentID, p.id, cmd)
		if (err == nil && v != 2) || (err != nil && v != 0) {
			err = errors.New("invalid receipt")
		}
		done <- err
	}()
	return done
}

func (p *reviewProbe) checkRows(t *testing.T, n int) {
	t.Helper()
	var v, count int
	err := p.supply.QueryRowContext(t.Context(), "SELECT version,(SELECT COUNT(*) FROM synthetic_ticket_action WHERE tenant_id=? AND ticket_id=?) FROM synthetic_ticket WHERE tenant_id=? AND ticket_id=?", p.a[:], p.id[:], p.a[:], p.id[:]).Scan(&v, &count)
	if err != nil || count != n || v != n+1 {
		t.Fatal("expected", n, "actions; got", v, count, err)
	}
}

const lockTicket = "SELECT version FROM synthetic_ticket WHERE tenant_id=? FOR UPDATE"

func TestTicketConcurrent(t *testing.T) {
	p := seedReview(t, 61)
	lock := p.hold(t, lockTicket)
	a, b := p.write(t.Context(), 1), p.write(t.Context(), 2)
	p.waitSQL(t, "SELECT q.version", 2)
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	first, second := <-a, <-b
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, rbac.ErrHidden) {
		t.Fatal(first, second)
	}
	p.checkRows(t, 1)
}

// Revoke in the IAM fixture transaction, then run the real epoch barrier.
func (p *reviewProbe) revoke(t *testing.T) <-chan error {
	t.Helper()
	f, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil {
		t.Fatal(err)
	}
	inventorySQL(t, p.iam, `UPDATE tenant t JOIN synthetic_ticket_grant g ON g.tenant_id=t.tenant_id
 SET t.epoch=2,g.revoked_at=UTC_TIMESTAMP(6) WHERE t.tenant_id=? AND t.epoch=1 AND g.ticket_id=?`, p.a[:], p.id[:])
	done := make(chan error, 1)
	go func() { done <- f.Recover(t.Context(), p.a) }()
	p.waitSQL(t, "UPDATE tenant_fence SET epoch", 1)
	return done
}

func TestTicketWriteFirst(t *testing.T) {
	p := seedReview(t, 62)
	lock := p.hold(t, lockTicket)
	write := p.write(t.Context(), 1)
	p.waitSQL(t, "SELECT q.version", 1)
	release := p.revoke(t)
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-write; err != nil {
		t.Fatal(err)
	}
	if err := <-release; err != nil {
		t.Fatal(err)
	}
	if err := <-p.write(t.Context(), 1); !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal("old grant", err)
	}
	if v, err := quality.LookupTicketReceipt(t.Context(), p.access, parentID, p.id, p.cmd); v != 0 || !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal("stale receipt", v, err)
	}
	fresh := p.reviewer(t, 30, 30, 2)
	p.deniedReceipt(t, fresh, p.id, p.cmd)
	p.allowDecision(t, p.id, 30, 2)
	p.checkConflict(t, fresh)
	p.checkRows(t, 1)
}

func TestTicketRevokeFirst(t *testing.T) {
	p := seedReview(t, 63)
	lock := p.hold(t, "SELECT epoch FROM tenant_fence WHERE tenant_id=? FOR UPDATE")
	release := p.revoke(t)
	write := p.write(t.Context(), 1)
	p.waitSQL(t, "SELECT epoch FROM tenant_fence WHERE tenant_id", 1)
	if err := lock.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-release; err != nil {
		t.Fatal(err)
	}
	if err := <-write; !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal("old grant", err)
	}
	p.checkRows(t, 0)
	fresh := p.reviewer(t, 30, 30, 2)
	if _, err := quality.ApplyTicket(t.Context(), fresh, parentID, p.id, p.cmd); !errors.Is(err, rbac.ErrHidden) {
		t.Fatal(err)
	}
	p.allowDecision(t, p.id, 30, 2)
	if v, err := quality.ApplyTicket(t.Context(), fresh, parentID, p.id, p.cmd); v != 2 || err != nil {
		t.Fatal(v, err)
	}
	p.checkRows(t, 1)
}
