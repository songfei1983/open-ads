package rbac

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

func (h synthetic) vote(w http.ResponseWriter, r *http.Request, s Session, id ID, resource string) {
	p := s.Subject
	admin := Binding{"tenant_admin", "tenant", p.Tenant}
	action := map[string]string{"organizations": "organization.manage", "memberships": "membership.manage", "role-bindings": "binding.manage"}[resource]
	if p.Service || !hasGrant(s, admin) || !Eligible(p, admin, "tenant", p.Tenant, action) {
		writeFailure(w, 404, "not_found")
		return
	}
	match := r.Header.Get("If-Match")
	if match == "" {
		writeFailure(w, 428, "precondition_required")
		return
	}
	raw, err := strconv.Unquote(match)
	version, parseErr := strconv.ParseUint(raw, 10, 64)
	if err != nil || parseErr != nil || version == 0 || strconv.Quote(strconv.FormatUint(version, 10)) != match || len(r.Header.Values("If-Match")) != 1 {
		writeFailure(w, 400, "bad_request")
		return
	}
	status := h.revoke(r.Context(), s, id, version, resource)
	if status == 204 && h.fence != nil && h.fence.Recover(r.Context(), p.Tenant) != nil {
		writeFailure(w, 503, "revocation_committed_fence_pending")
		return
	}
	if status >= 400 {
		writeFailure(w, status, map[int]string{404: "not_found", 409: "conflict", 412: "precondition_failed", 503: "unavailable"}[status])
		return
	}
	w.WriteHeader(status)
}

func hasGrant(s Session, want Binding) bool {
	for _, g := range s.Grants {
		if g == want {
			return true
		}
	}
	return false
}

// All membership writers must take the tenant lock first. Revocation never
// grants access, and the synthetic route cannot remove an administrator.
func (h synthetic) revoke(ctx context.Context, s Session, id ID, version uint64, resource string) (result int) {
	if h.repo.DB == nil {
		return 503
	}
	tx, err := h.repo.DB.BeginTx(ctx, nil)
	if err != nil {
		return 503
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			result = 503
		}
	}()
	p := s.Subject
	var epoch uint64
	err = tx.QueryRowContext(ctx, "SELECT epoch FROM tenant WHERE tenant_id=? FOR UPDATE", p.Tenant[:]).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return 404
	}
	if err != nil {
		return 503
	}
	if epoch != p.Epoch || !time.Now().Before(s.Expires) {
		return 404
	}
	if status := liveAdmin(ctx, tx, p.Tenant, p.Actor[:], p.Membership[:], p.Organization[:], p.Kind); status != 0 {
		return status
	}
	return finishRemoval(ctx, tx, p, resource, id, version)
}

func finishRemoval(ctx context.Context, tx *sql.Tx, p Principal, resource string, id ID, version uint64) int {
	var status int
	action, change := resource+".revoke", "revoke"
	if resource == "role-bindings" {
		status = recordVote(ctx, tx, p, id, version)
		resource = "role_binding"
		action = "binding.revoke.confirm"
		if status == 202 {
			action, change = "binding.revoke.request", "none"
		}
	} else {
		status = removeLeaf(ctx, tx, p, resource, id, version)
	}
	if status != 202 && status != 204 {
		return status
	}
	event, request := uuid.New(), uuid.New()
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_event(tenant_id,id,actor_id,request_id,action_name,resource_type,resource_id,policy_version,outcome,change_kind,occurred_at)
 VALUES (?,?,?,?,?,?,?,1,'allow',?,UTC_TIMESTAMP(6))`, p.Tenant[:], event[:], p.Actor[:], request[:], action, resource, id[:], change)
	if err != nil || tx.Commit() != nil {
		return 503
	}
	return status
}

func liveAdmin(ctx context.Context, tx *sql.Tx, tenant ID, actor, membership, home []byte, kind string) int {
	var ok int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM membership m
 JOIN principal p ON p.tenant_id=m.tenant_id AND p.id=m.principal_id
 JOIN organization o ON o.tenant_id=m.tenant_id AND o.id=m.organization_id
 JOIN role_binding b ON b.tenant_id=m.tenant_id AND b.membership_id=m.id
 WHERE m.tenant_id=? AND m.id=? AND p.id=? AND p.kind='human'
 AND (? IS NULL OR (o.id=? AND o.kind=?))
 AND b.role_name='tenant_admin' AND b.scope_type='tenant' AND b.scope_id=m.tenant_id
 AND m.revoked_at IS NULL AND p.revoked_at IS NULL AND o.revoked_at IS NULL AND b.revoked_at IS NULL
 LIMIT 1 FOR UPDATE`, tenant[:], membership, actor, home, home, kind).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return 404
	}
	if err != nil {
		return 503
	}
	return 0
}

func recordVote(ctx context.Context, tx *sql.Tx, p Principal, id ID, version uint64) int {
	var current uint64
	err := tx.QueryRowContext(ctx, `SELECT version FROM role_binding WHERE tenant_id=? AND id=?
 AND role_name<>'tenant_admin' AND revoked_at IS NULL FOR UPDATE`, p.Tenant[:], id[:]).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return 404
	}
	if err != nil {
		return 503
	}
	if version != current {
		return 412
	}
	var actor, member []byte
	err = tx.QueryRowContext(ctx, `SELECT actor_id,membership_id FROM pending_revocation WHERE tenant_id=? AND binding_id=?
 AND binding_version=? AND epoch=? AND expires_at>UTC_TIMESTAMP(6) FOR UPDATE`, p.Tenant[:], id[:], version, p.Epoch).Scan(&actor, &member)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO pending_revocation(tenant_id,binding_id,binding_version,epoch,actor_id,membership_id,expires_at)
 VALUES (?,?,?,?,?,?,UTC_TIMESTAMP(6)+INTERVAL 5 MINUTE)
 ON DUPLICATE KEY UPDATE binding_version=VALUES(binding_version),epoch=VALUES(epoch),actor_id=VALUES(actor_id),
 membership_id=VALUES(membership_id),expires_at=VALUES(expires_at)`, p.Tenant[:], id[:], version, p.Epoch, p.Actor[:], p.Membership[:])
		if err != nil {
			return 503
		}
		return 202
	}
	if err != nil || len(actor) != 16 || len(member) != 16 {
		return 503
	}
	if ID(actor) == p.Actor {
		return 409
	}
	if status := liveAdmin(ctx, tx, p.Tenant, actor, member, nil, ""); status != 0 {
		return status
	}
	return applyRevocation(ctx, tx, p, id, version)
}

func applyRevocation(ctx context.Context, tx *sql.Tx, p Principal, id ID, version uint64) int {
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{"UPDATE role_binding SET version=version+1,revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=? AND id=? AND version=? AND revoked_at IS NULL", []any{p.Tenant[:], id[:], version}},
		{"UPDATE tenant SET epoch=epoch+1 WHERE tenant_id=? AND epoch=?", []any{p.Tenant[:], p.Epoch}},
		{"DELETE FROM pending_revocation WHERE tenant_id=? AND binding_id=? AND expires_at>UTC_TIMESTAMP(6)", []any{p.Tenant[:], id[:]}},
	} {
		result, err := tx.ExecContext(ctx, stmt.query, stmt.args...)
		if err != nil {
			return 503
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return 503
		}
	}
	return 204
}
