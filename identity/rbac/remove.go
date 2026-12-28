package rbac

import (
	"context"
	"database/sql"
	"errors"
)

// Removal is restricted to leaves. In particular, deleting a membership can
// never act as an alternative to independently confirmed grant revocation.
// All membership, binding and child creation must hold the same tenant lock.
func removeLeaf(ctx context.Context, tx *sql.Tx, p Principal, resource string, id ID, version uint64) int {
	table := "membership"
	guard := "SELECT EXISTS(SELECT 1 FROM role_binding WHERE tenant_id=? AND membership_id=? AND revoked_at IS NULL)"
	args := []any{p.Tenant[:], id[:]}
	switch resource {
	case "organizations":
		table = "organization"
		guard = `SELECT EXISTS(SELECT 1 FROM organization WHERE tenant_id=? AND parent_id=? AND revoked_at IS NULL)
 OR EXISTS(SELECT 1 FROM membership WHERE tenant_id=? AND organization_id=? AND revoked_at IS NULL)
 OR EXISTS(SELECT 1 FROM role_binding WHERE tenant_id=? AND target_org=? AND revoked_at IS NULL)`
		args = append(args, p.Tenant[:], id[:], p.Tenant[:], id[:])
	case "memberships":
	default:
		return 404
	}
	var current uint64
	err := tx.QueryRowContext(ctx, "SELECT version FROM "+table+" WHERE tenant_id=? AND id=? AND revoked_at IS NULL FOR UPDATE", p.Tenant[:], id[:]).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return 404
	}
	if err != nil {
		return 503
	}
	if version != current {
		return 412
	}
	var blocked bool
	if err := tx.QueryRowContext(ctx, guard, args...).Scan(&blocked); err != nil {
		return 503
	}
	if blocked {
		return 409
	}
	result, err := tx.ExecContext(ctx, "UPDATE "+table+" SET version=version+1,revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=? AND id=? AND version=? AND revoked_at IS NULL", p.Tenant[:], id[:], version)
	if !changedOne(result, err) {
		return 503
	}
	if !changedOne(tx.ExecContext(ctx, "UPDATE tenant SET epoch=epoch+1 WHERE tenant_id=? AND epoch=?", p.Tenant[:], p.Epoch)) {
		return 503
	}
	return 204
}

func changedOne(result sql.Result, err error) bool {
	if err != nil {
		return false
	}
	n, err := result.RowsAffected()
	return err == nil && n == 1
}
