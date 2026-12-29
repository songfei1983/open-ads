package rbac

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// SegmentReader rechecks a read-only projection against the IAM primary.
// The second check is the authorization point for releasing the buffered value.
type SegmentReader struct {
	db       *sql.DB
	sessions map[[32]byte]Session
}

func NewSyntheticSegmentReader(db *sql.DB, credentials map[string]Session) (*SegmentReader, error) {
	if db == nil {
		return nil, ErrUnavailable
	}
	sessions, err := copySessions(credentials)
	if err != nil {
		return nil, err
	}
	return &SegmentReader{db, sessions}, nil
}

func (s *SegmentReader) Version(ctx context.Context, token string, lookup func(context.Context, ID) (uint64, error)) (uint64, error) {
	session, ok := s.sessions[sha256.Sum256([]byte(token))]
	if !ok || !time.Now().Before(session.Expires) {
		return 0, ErrUnauthenticated
	}
	p := session.Subject
	if p.Service || lookup == nil || !slices.ContainsFunc(session.Grants, func(g Binding) bool { return Eligible(p, g, "tenant", p.Tenant, "segment.version.read") }) {
		return 0, ErrHidden
	}
	if err := s.check(ctx, session); err != nil {
		return 0, err
	}
	v, err := lookup(ctx, p.Tenant)
	if authErr := s.check(ctx, session); authErr != nil {
		return 0, authErr
	}
	if err != nil {
		return 0, err
	}
	return v, nil
}

func (s *SegmentReader) check(ctx context.Context, session Session) error {
	p := session.Subject
	var ok int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tenant t
 JOIN fence_release f ON f.tenant_id=t.tenant_id AND f.released_epoch=t.epoch
 JOIN membership m ON m.tenant_id=t.tenant_id
 JOIN principal u ON u.tenant_id=t.tenant_id AND u.id=m.principal_id
 JOIN organization o ON o.tenant_id=t.tenant_id AND o.id=m.organization_id
 JOIN role_binding b ON b.tenant_id=t.tenant_id AND b.membership_id=m.id
 WHERE t.tenant_id=? AND t.epoch=? AND m.id=? AND u.id=? AND u.kind='human'
 AND o.id=? AND o.kind=? AND b.role_name='tenant_admin' AND b.scope_type='tenant' AND b.scope_id=t.tenant_id
 AND m.revoked_at IS NULL AND u.revoked_at IS NULL AND o.revoked_at IS NULL AND b.revoked_at IS NULL LIMIT 1`,
		p.Tenant[:], p.Epoch, p.Membership[:], p.Actor[:], p.Organization[:], p.Kind).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrHidden
	}
	if err != nil || ctx.Err() != nil {
		return ErrUnavailable
	}
	if !time.Now().Before(session.Expires) {
		return ErrUnauthenticated
	}
	return nil
}
