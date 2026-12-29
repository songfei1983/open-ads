//go:build draftlive

package rbac

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"time"
)

// WithFinance holds the demand epoch through the local ledger commit. The
// membership check also protects reconciliation after a decision has expired.
func (f *Fence) WithFinance(ctx context.Context, d *Decisions, token string, use func(*sql.Tx, Principal) error) error {
	if d == nil || d.db != f.identity || use == nil {
		return ErrUnavailable
	}
	session, ok := d.sessions[sha256.Sum256([]byte(token))]
	if !ok || !time.Now().Before(session.Expires) {
		return ErrUnauthenticated
	}
	p := session.Subject
	role := Binding{"finance", "organization", p.Organization}
	if p.Service || p.Kind != "advertiser" || !hasGrant(session, role) || !Eligible(p, role, role.Scope, role.Target, "ledger.read") {
		return ErrHidden
	}
	return f.WithWrite(ctx, "demand", p, func(tx *sql.Tx, _ ID) error {
		if err := d.checkHome(ctx, p); err != nil {
			return err
		}
		if !time.Now().Before(session.Expires) {
			return ErrUnauthenticated
		}
		return use(tx, p)
	})
}

func (d *Decisions) checkHome(ctx context.Context, p Principal) (result error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrUnavailable
	}
	defer func() {
		if tx.Rollback() != nil {
			result = ErrUnavailable
		}
	}()
	if err := financeMember(ctx, tx, p.Tenant, p.Actor, p.Membership, p.Organization); err != nil {
		return err
	}
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM membership m JOIN organization o ON o.tenant_id=m.tenant_id AND o.id=m.organization_id WHERE m.tenant_id=? AND m.id=? AND o.id=? AND o.kind='advertiser')`, p.Tenant[:], p.Membership[:], p.Organization[:]).Scan(&valid)
	if err != nil {
		return ErrUnavailable
	}
	if !valid {
		return ErrHidden
	}
	return nil
}
