package rbac

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"

	"github.com/google/uuid"
)

type recipient struct {
	actor, home                                   uuid.UUID
	kind, homeKind, targetKind                    string
	membershipVersion, homeVersion, targetVersion uint64
}

func (r recipient) allowed(item *record) bool {
	if r.kind == "service" && item.Role != "readonly" {
		return false
	}
	switch item.Role {
	case "tenant_admin":
		return false
	case "agency_operator":
		return r.homeKind == "agency" && r.targetKind == "advertiser"
	case "advertiser_operator", "publisher_operator":
		return r.home == *item.Target && r.homeKind == item.Scope
	case "reviewer":
		return r.targetKind == "advertiser"
	case "finance", "readonly":
		return item.Scope == "organization"
	default:
		return false
	}
}

func (r recipient) digest(payload [32]byte) []byte {
	h := sha256.New()
	h.Write(payload[:])
	h.Write(r.actor[:])
	h.Write(r.home[:])
	for _, v := range []uint64{r.membershipVersion, r.homeVersion, r.targetVersion} {
		h.Write(binary.BigEndian.AppendUint64(nil, v))
	}
	return h.Sum(nil)
}

func resolveRecipient(ctx context.Context, tx *sql.Tx, p Principal, item *record) (recipient, int) {
	var r recipient
	if item.Role == "tenant_admin" {
		return r, 403
	}
	err := tx.QueryRowContext(ctx, `SELECT a.id,o.id,a.kind,o.kind,s.kind,m.version,o.version,s.version
 FROM membership m JOIN principal a ON a.tenant_id=m.tenant_id AND a.id=m.principal_id
 JOIN organization o ON o.tenant_id=m.tenant_id AND o.id=m.organization_id
 JOIN organization s ON s.tenant_id=m.tenant_id AND s.id=?
 WHERE m.tenant_id=? AND m.id=? AND m.revoked_at IS NULL AND a.revoked_at IS NULL
 AND o.revoked_at IS NULL AND s.revoked_at IS NULL
 AND (a.kind='human' OR EXISTS (SELECT 1 FROM service_account sa WHERE sa.tenant_id=a.tenant_id AND sa.principal_id=a.id AND sa.revoked_at IS NULL))
 FOR UPDATE`, item.Target[:], p.Tenant[:], item.Membership[:]).Scan(&r.actor, &r.home, &r.kind, &r.homeKind, &r.targetKind, &r.membershipVersion, &r.homeVersion, &r.targetVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return r, 404
	}
	if err != nil {
		return r, 503
	}
	if ID(r.actor) == p.Actor || !r.allowed(item) {
		return r, 403
	}
	return r, 0
}

// The caller serializes all policy changes on the tenant row. A confirmed
// or expired request key is never reused, including after a lost response.
func grant(ctx context.Context, tx *sql.Tx, p Principal, key uuid.UUID, payload [32]byte, item *record) int {
	target, status := resolveRecipient(ctx, tx, p, item)
	if status != 0 {
		return status
	}
	digest := target.digest(payload)
	var previous []byte
	var actor, member uuid.UUID
	var pending bool
	err := tx.QueryRowContext(ctx, `SELECT digest,actor_id,membership_id,epoch=? AND expires_at>UTC_TIMESTAMP(6) AND binding_id IS NULL
 FROM grant_request WHERE tenant_id=? AND request_key=? FOR UPDATE`, p.Epoch, p.Tenant[:], key[:]).Scan(&previous, &actor, &member, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.ExecContext(ctx, `INSERT INTO grant_request(tenant_id,request_key,digest,epoch,actor_id,membership_id,expires_at)
 VALUES(?,?,?,?,?,?,UTC_TIMESTAMP(6)+INTERVAL 5 MINUTE)`, p.Tenant[:], key[:], digest, p.Epoch, p.Actor[:], p.Membership[:])
		if err != nil || grantAudit(ctx, tx, p, key, "request", "none") != nil {
			return 503
		}
		return 202
	}
	if err != nil {
		return 503
	}
	if !pending || ID(actor) == p.Actor || actor == target.actor || !bytes.Equal(digest, previous) {
		return 409
	}
	if status := liveAdmin(ctx, tx, p.Tenant, actor[:], member[:], nil, ""); status != 0 {
		return status
	}
	return confirmGrant(ctx, tx, p, key, item)
}

func grantAudit(ctx context.Context, tx *sql.Tx, p Principal, key uuid.UUID, action, change string) error {
	event, request := uuid.New(), uuid.New()
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_event(tenant_id,id,actor_id,request_id,action_name,resource_type,resource_id,policy_version,outcome,change_kind,occurred_at)
 VALUES (?,?,?,?,?,'grant_request',?,1,'allow',?,UTC_TIMESTAMP(6))`, p.Tenant[:], event[:], p.Actor[:], request[:], "binding.grant."+action, key[:], change)
	return err
}

func confirmGrant(ctx context.Context, tx *sql.Tx, p Principal, key uuid.UUID, item *record) int {
	item.ID = uuid.New()
	res, err := tx.ExecContext(ctx, `INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id)
 SELECT ?,?,?,?,?,? FROM DUAL WHERE NOT EXISTS (SELECT 1 FROM role_binding WHERE tenant_id=? AND membership_id=? AND role_name=? AND scope_type=? AND scope_id=? AND revoked_at IS NULL)`,
		p.Tenant[:], item.ID[:], item.Membership[:], item.Role, item.Scope, item.Target[:], p.Tenant[:], item.Membership[:], item.Role, item.Scope, item.Target[:])
	if err != nil {
		return 503
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return 409
	}
	res, err = tx.ExecContext(ctx, `UPDATE grant_request SET confirmed_by=?,binding_id=? WHERE tenant_id=? AND request_key=? AND expires_at>UTC_TIMESTAMP(6) AND binding_id IS NULL`, p.Actor[:], item.ID[:], p.Tenant[:], key[:])
	if err != nil {
		return 503
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return 409
	}
	res, err = tx.ExecContext(ctx, "UPDATE tenant SET epoch=epoch+1 WHERE tenant_id=? AND epoch=?", p.Tenant[:], p.Epoch)
	if err != nil {
		return 503
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return 503
	}
	if grantAudit(ctx, tx, p, key, "approve", "approve") != nil {
		return 503
	}
	return 201
}
