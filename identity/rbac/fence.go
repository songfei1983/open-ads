package rbac

import (
	"context"
	"database/sql"
	"errors"
)

// The only trusted source is a primary connection to the identity database.
// No epoch, target list or acknowledgement comes from an HTTP request.
type authority interface {
	state(context.Context, ID) (uint64, uint64, error)
	release(context.Context, ID, uint64) error
}

type participant interface {
	advance(context.Context, ID, string, uint64) error
}

type cohort struct {
	source         authority
	supply, demand participant
}

func (c cohort) recover(ctx context.Context, id ID) error {
	e, released, err := c.source.state(ctx, id)
	if err != nil || id == (ID{}) || e == 0 || released > e {
		return ErrUnavailable
	}
	if c.supply.advance(ctx, id, "supply", e) != nil || c.demand.advance(ctx, id, "demand", e) != nil {
		return ErrUnavailable
	}
	return c.source.release(ctx, id, e)
}

// Fence is opt-in. Both stores must have independently provisioned rows.
type Fence struct{ identity, supply, demand *sql.DB }

func NewFence(identity, supply, demand *sql.DB) (*Fence, error) {
	if identity == nil || supply == nil || demand == nil || identity == supply || identity == demand || supply == demand {
		return nil, ErrUnavailable
	}
	return &Fence{identity, supply, demand}, nil
}

func (f *Fence) Recover(ctx context.Context, id ID) error {
	return (cohort{sqlAuthority{f.identity}, sqlTarget{f.supply}, sqlTarget{f.demand}}).recover(ctx, id)
}

type sqlAuthority struct{ db *sql.DB }

func (a sqlAuthority) state(ctx context.Context, id ID) (uint64, uint64, error) {
	var e, r uint64
	err := a.db.QueryRowContext(ctx, `SELECT t.epoch,COALESCE(f.released_epoch,0) FROM tenant t
 LEFT JOIN fence_release f ON f.tenant_id=t.tenant_id WHERE t.tenant_id=?`, id[:]).Scan(&e, &r)
	return e, r, err
}

func (a sqlAuthority) release(ctx context.Context, id ID, e uint64) error {
	_, err := a.db.ExecContext(ctx, `INSERT INTO fence_release(tenant_id,released_epoch)
 SELECT tenant_id,epoch FROM tenant WHERE tenant_id=? AND epoch=?
 ON DUPLICATE KEY UPDATE released_epoch=GREATEST(released_epoch,VALUES(released_epoch))`, id[:], e)
	if err != nil {
		return ErrUnavailable
	}
	current, r, err := a.state(ctx, id)
	if err != nil || current != e || r != e {
		return ErrUnavailable
	}
	return nil
}

type sqlTarget struct{ db *sql.DB }

func (s sqlTarget) advance(ctx context.Context, id ID, name string, e uint64) error {
	// The exclusive update drains every admitted transaction holding the shared lock.
	_, err := s.db.ExecContext(ctx, "UPDATE tenant_fence SET epoch=? WHERE tenant_id=? AND target_name=? AND epoch<=?", e, id[:], name, e)
	if err != nil {
		return ErrUnavailable
	}
	var saved uint64
	err = s.db.QueryRowContext(ctx, "SELECT epoch FROM tenant_fence WHERE tenant_id=? AND target_name=?", id[:], name).Scan(&saved)
	if err != nil || saved != e {
		return ErrUnavailable
	}
	return nil
}

// WithWrite is an epoch barrier, not an authorization decision. A trusted adapter
// must authorize first and scope all DML to the supplied tenant using this tx.
// Never commit the tx in the callback. A commit error requires reconciliation.
func (f *Fence) WithWrite(ctx context.Context, target string, p Principal, write func(*sql.Tx, ID) error) (result error) {
	db := f.supply
	switch target {
	case "supply":
	case "demand":
		db = f.demand
	default:
		return ErrUnavailable
	}
	if !p.valid() || write == nil {
		return ErrUnavailable
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return ErrUnavailable
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			result = ErrUnavailable
		}
	}()
	var local uint64
	err = tx.QueryRowContext(ctx, "SELECT epoch FROM tenant_fence WHERE tenant_id=? AND target_name=? LOCK IN SHARE MODE", p.Tenant[:], target).Scan(&local)
	if err != nil || local != p.Epoch {
		return ErrUnavailable
	}
	current, released, err := (sqlAuthority{f.identity}).state(ctx, p.Tenant)
	if err != nil || current != local || released != local {
		return ErrUnavailable
	}
	if err := write(tx, p.Tenant); err != nil {
		return err
	}
	if tx.Commit() != nil {
		return ErrCommitUnknown
	}
	return nil
}

var ErrCommitUnknown = errors.New("target commit unknown; reconcile before retry")
