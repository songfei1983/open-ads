package rbac

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Decision names one immutable, synthetic proposal. Digest is the caller's
// canonical content hash. No amount, recipient data or funding instructions.
type Decision struct {
	ID, Organization ID
	Version          uint64
	Digest           [32]byte
}

// Decisions records policy evidence only. It never issues a transferable
// approval or executes a payment. Each voter presents their own credential.
type Decisions struct {
	db       *sql.DB
	sessions map[[32]byte]Session
}

func NewSyntheticDecisions(db *sql.DB, credentials map[string]Session) (*Decisions, error) {
	if db == nil {
		return nil, ErrUnavailable
	}
	sessions, err := copySessions(credentials)
	if err != nil {
		return nil, err
	}
	return &Decisions{db, sessions}, nil
}

func (d *Decisions) Propose(ctx context.Context, token string, input Decision) error {
	return d.decide(ctx, token, input, "payment.request")
}
func (d *Decisions) Approve(ctx context.Context, token string, input Decision) error {
	return d.decide(ctx, token, input, "payment.approve")
}

func (d *Decisions) decide(ctx context.Context, token string, input Decision, action string) (result error) {
	s, ok := d.sessions[sha256.Sum256([]byte(token))]
	if !ok || !time.Now().Before(s.Expires) {
		return ErrUnauthenticated
	}
	p := s.Subject
	defer func() {
		if errors.Is(result, ErrHidden) {
			audit := denialWriter{db: d.db, actor: p, method: action, resource: "payment_decision", request: uuid.New()}
			audit.record(ctx)
		}
	}()
	g := Binding{"finance", "organization", input.Organization}
	if p.Service || !hasGrant(s, g) || !Eligible(p, g, g.Scope, g.Target, action) || input.ID == (ID{}) || input.Version == 0 || input.Digest == ([32]byte{}) {
		return ErrHidden
	}
	return d.transact(ctx, s, input, action)
}

func (d *Decisions) transact(ctx context.Context, s Session, input Decision, action string) (result error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return ErrUnavailable
	}
	defer func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			result = ErrUnavailable
		}
	}()
	p := s.Subject
	var epoch uint64
	if err := tx.QueryRowContext(ctx, "SELECT epoch FROM tenant WHERE tenant_id=? FOR UPDATE", p.Tenant[:]).Scan(&epoch); err != nil {
		return ErrUnavailable
	}
	if epoch != p.Epoch || !time.Now().Before(s.Expires) {
		return ErrHidden
	}
	if err := financeMember(ctx, tx, p.Tenant, p.Actor, p.Membership, input.Organization); err != nil {
		return err
	}
	changed, err := applyDecision(ctx, tx, p, input, action)
	if err != nil || !changed {
		return err
	}
	event, request := uuid.New(), uuid.New()
	change := "create"
	if action == "payment.approve" {
		change = "approve"
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_event(tenant_id,id,actor_id,request_id,action_name,resource_type,resource_id,policy_version,outcome,change_kind,occurred_at)
 VALUES(?,?,?,?,?,'payment_decision',?,1,'allow',?,UTC_TIMESTAMP(6))`, p.Tenant[:], event[:], p.Actor[:], request[:], action, input.ID[:], change)
	if err != nil {
		return ErrUnavailable
	}
	if tx.Commit() != nil {
		return ErrCommitUnknown
	}
	return nil
}

func financeMember(ctx context.Context, tx *sql.Tx, tenant, actor, member, org ID) error {
	var ok int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM membership m
 JOIN principal p ON p.tenant_id=m.tenant_id AND p.id=m.principal_id
 JOIN organization home ON home.tenant_id=m.tenant_id AND home.id=m.organization_id
 JOIN role_binding b ON b.tenant_id=m.tenant_id AND b.membership_id=m.id
 JOIN organization o ON o.tenant_id=b.tenant_id AND o.id=b.scope_id
 WHERE m.tenant_id=? AND p.id=? AND m.id=? AND o.id=? AND p.kind='human'
 AND b.role_name='finance' AND b.scope_type='organization'
 AND m.revoked_at IS NULL AND p.revoked_at IS NULL AND b.revoked_at IS NULL
 AND home.revoked_at IS NULL AND o.revoked_at IS NULL LIMIT 1 FOR UPDATE`, tenant[:], actor[:], member[:], org[:]).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrHidden
	}
	if err != nil {
		return ErrUnavailable
	}
	return nil
}

func applyDecision(ctx context.Context, tx *sql.Tx, p Principal, in Decision, action string) (bool, error) {
	var digest, reviewer []byte
	var actor, member, org uuid.UUID
	var version uint64
	var live bool
	err := tx.QueryRowContext(ctx, `SELECT organization_id,subject_version,digest,proposer,membership_id,reviewer,
 epoch=? AND expires_at>UTC_TIMESTAMP(6) FROM payment_decision WHERE tenant_id=? AND decision_id=? FOR UPDATE`, p.Epoch, p.Tenant[:], in.ID[:]).Scan(&org, &version, &digest, &actor, &member, &reviewer, &live)
	if errors.Is(err, sql.ErrNoRows) {
		if action != "payment.request" {
			return false, ErrHidden
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO payment_decision(tenant_id,decision_id,organization_id,subject_version,digest,epoch,proposer,membership_id,expires_at)
 VALUES(?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6)+INTERVAL 5 MINUTE)`, p.Tenant[:], in.ID[:], in.Organization[:], in.Version, in.Digest[:], p.Epoch, p.Actor[:], p.Membership[:])
		if err != nil {
			return false, ErrUnavailable
		}
		return true, nil
	}
	if err != nil {
		return false, ErrUnavailable
	}
	if !live || ID(org) != in.Organization || version != in.Version || !bytes.Equal(digest, in.Digest[:]) {
		return false, ErrHidden
	}
	if action == "payment.request" {
		if p.Actor != ID(actor) || p.Membership != ID(member) {
			return false, ErrHidden
		}
		return false, nil
	}
	return reviewDecision(ctx, tx, p, in, ID(actor), ID(member), reviewer)
}

func reviewDecision(ctx context.Context, tx *sql.Tx, p Principal, in Decision, actor, member ID, reviewer []byte) (bool, error) {
	if actor == p.Actor {
		return false, ErrHidden
	}
	if err := financeMember(ctx, tx, p.Tenant, actor, member, in.Organization); err != nil {
		return false, err
	}
	if reviewer != nil {
		if !bytes.Equal(reviewer, p.Actor[:]) {
			return false, ErrHidden
		}
		return false, nil
	}
	if !changedOne(tx.ExecContext(ctx, "UPDATE payment_decision SET reviewer=? WHERE tenant_id=? AND decision_id=? AND reviewer IS NULL AND expires_at>UTC_TIMESTAMP(6)", p.Actor[:], p.Tenant[:], in.ID[:])) {
		return false, ErrUnavailable
	}
	return true, nil
}
