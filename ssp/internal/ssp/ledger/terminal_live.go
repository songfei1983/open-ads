//go:build frequencylive

package ledger

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// Opportunity binds one verified synthetic issuance. No subject or bearer
// credential is retained. Scope covers the independently expected claims.
type Opportunity struct {
	Tenant                       string
	ID                           [16]byte
	Hold, Source, Binding, Scope [32]byte
	Generation, Policy           uint64
	Latest, Deadline, Upper      time.Time
}

// Terminal is local evidence read under the authority lock, not a portable signature.
type Terminal struct {
	Opportunity Opportunity
	Absent      bool
	EventID     string
	At          time.Time
}

type Gate struct {
	tx     *sql.Tx
	scope  Opportunity
	store  *Store
	issued int64
	closed sql.NullInt64
}

// Check ordering and range before UnixNano: out-of-range instants can
// otherwise alias an existing registration when encoded as int64.
func (o Opportunity) valid(tenant string) bool {
	return o.Tenant == tenant && o.ID != ([16]byte{}) && o.Hold != ([32]byte{}) && o.Source != ([32]byte{}) &&
		o.Scope != ([32]byte{}) && o.Binding != ([32]byte{}) && o.Generation != 0 && o.Policy != 0 &&
		o.Latest.UTC().Year() >= 1970 && o.Latest.Before(o.Deadline) && !o.Deadline.After(o.Upper) && o.Upper.UTC().Year() <= 2261
}

func (s *Store) RegisterFrequency(ctx context.Context, o Opportunity, issued time.Time) error {
	if !o.valid(s.tenantID) || issued.UTC().Year() < 1970 || issued.After(o.Latest) {
		return errAcceptance
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer rollback(tx)
	_, err = tx.ExecContext(ctx, `INSERT INTO fc_gate(tenant_id,opportunity,hold_ref,source_key,binding,scope_hash,gen,policy_ver,issued_ns,latest_ns,deadline_ns,upper_ns)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, s.tenant, o.ID[:], o.Hold[:], o.Source[:], o.Binding[:], o.Scope[:], o.Generation, o.Policy, issued.UnixNano(), o.Latest.UnixNano(), o.Deadline.UnixNano(), o.Upper.UnixNano())
	if err != nil {
		return err
	}
	// Lock even an in-flight legacy insert before publishing this registration.
	var found []byte
	err = tx.QueryRowContext(ctx, `SELECT event_id FROM ssp_delivery_event WHERE tenant_id=? AND source_event_key=? FOR UPDATE`, s.tenant, o.Source[:]).Scan(&found)
	if !errors.Is(err, sql.ErrNoRows) {
		return errAcceptance
	}
	return tx.Commit()
}

func (s *Store) LockFrequency(ctx context.Context, o Opportunity) (*Gate, error) {
	if !o.valid(s.tenantID) {
		return nil, errAcceptance
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	g := &Gate{store: s, tx: tx, scope: o}
	err = tx.QueryRowContext(ctx, `SELECT issued_ns,closed_ns FROM fc_gate WHERE tenant_id=? AND opportunity=? AND hold_ref=? AND source_key=? AND binding=? AND scope_hash=?
AND gen=? AND policy_ver=? AND latest_ns=? AND deadline_ns=? AND upper_ns=? AND writer IS NULL FOR UPDATE`,
		s.tenant, o.ID[:], o.Hold[:], o.Source[:], o.Binding[:], o.Scope[:], o.Generation, o.Policy, o.Latest.UnixNano(), o.Deadline.UnixNano(), o.Upper.UnixNano()).Scan(&g.issued, &g.closed)
	if err != nil {
		rollback(tx)
		return nil, err
	}
	return g, nil
}

func (g *Gate) Close() {
	if g != nil {
		rollback(g.tx)
	}
}

// A delivery without its matching acceptance (or vice versa) is unresolved.
func (g *Gate) fact(ctx context.Context) (Terminal, error) {
	o := g.scope
	var event []byte
	var at int64
	err := g.tx.QueryRowContext(ctx, `SELECT e.event_id,f.accepted_ns FROM ssp_delivery_event e
JOIN fc_acceptance f USING(tenant_id,event_id)
WHERE e.tenant_id=? AND e.source_event_key=? AND f.opportunity=? AND f.hold_ref=? AND f.binding=?
AND f.gen=? AND f.policy_ver=? AND f.deadline_ns=? AND f.auction_id=e.auction_id AND f.imp_id=e.imp_id AND f.bid_id=e.bid_id`,
		g.store.tenant, o.Source[:], o.ID[:], o.Hold[:], o.Binding[:], o.Generation, o.Policy, o.Deadline.UnixNano()).Scan(&event, &at)
	if errors.Is(err, sql.ErrNoRows) {
		var orphan bool
		err = g.tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ssp_delivery_event WHERE tenant_id=? AND source_event_key=?)
OR EXISTS(SELECT 1 FROM fc_acceptance WHERE tenant_id=? AND opportunity=?)`, g.store.tenant, o.Source[:], g.store.tenant, o.ID[:]).Scan(&orphan)
		if err != nil || orphan {
			return Terminal{}, errAcceptance
		}
		return Terminal{}, nil
	}
	if err != nil || g.closed.Valid || at < g.issued || at >= o.Deadline.UnixNano() {
		return Terminal{}, errAcceptance
	}
	return Terminal{Opportunity: o, EventID: hex.EncodeToString(event), At: time.Unix(0, at).UTC()}, nil
}

func (s *Store) SealFrequency(ctx context.Context, o Opportunity, clock func() time.Time) (Terminal, error) {
	g, err := s.LockFrequency(ctx, o)
	if err != nil {
		return Terminal{}, err
	}
	defer g.Close()
	fact, err := g.fact(ctx)
	if err != nil || fact.EventID != "" {
		return fact, err
	}
	if !g.closed.Valid {
		if clock == nil {
			return Terminal{}, errAcceptance
		}
		now := clock().UTC()
		if now.Before(o.Deadline) || now.Year() > 2261 {
			return Terminal{}, errAcceptance
		}
		g.closed.Int64 = now.UnixNano()
		if _, err = g.tx.ExecContext(ctx, "UPDATE fc_gate SET closed_ns=? WHERE tenant_id=? AND opportunity=?", g.closed.Int64, s.tenant, o.ID[:]); err != nil {
			return Terminal{}, err
		}
		if err = g.tx.Commit(); err != nil {
			return Terminal{}, err
		}
	}
	return Terminal{Opportunity: o, Absent: true, At: time.Unix(0, g.closed.Int64).UTC()}, nil
}
