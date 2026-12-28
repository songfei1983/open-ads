package rbac

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

// CampaignAccess authorizes synthetic DSP drafts and SSP inventory. Organization
// IDs must be explicitly aligned with advertiser or publisher IDs at provisioning.
type CampaignAccess struct {
	fence    *Fence
	sessions map[[32]byte]Session
}

func (f *Fence) NewCampaignAccess(credentials map[string]Session) (*CampaignAccess, error) {
	sessions, err := copySessions(credentials)
	if err != nil {
		return nil, err
	}
	return &CampaignAccess{f, sessions}, nil
}

// Do checks a session ceiling and the live grant while the demand target
// holds its epoch lock. Callers must use only tx and scope DML to p.Tenant.
func (a *CampaignAccess) Do(ctx context.Context, token string, advertiser ID, action string, use func(context.Context, *sql.Tx, Principal) error) error {
	if action != "order.read" && action != "order.create" {
		return ErrHidden
	}
	return a.withGrant(ctx, token, "advertiser", "demand", advertiser, action, use)
}

// Upload restricts the callback to the live advertiser grant and demand fence.
func (a *CampaignAccess) Upload(ctx context.Context, token string, advertiser ID, use func(context.Context, *sql.Tx, Principal) error) error {
	return a.withGrant(ctx, token, "advertiser", "demand", advertiser, "creative.upload", use)
}

// Publication isolates creative review and campaign publication from draft operations.
func (a *CampaignAccess) Publication(ctx context.Context, token string, advertiser ID, action string, use func(context.Context, *sql.Tx, Principal) error) error {
	if action != "creative.review" && action != "campaign.publish" {
		return ErrHidden
	}
	return a.withGrant(ctx, token, "advertiser", "demand", advertiser, action, use)
}

// Inventory accepts only the publisher's own inventory permissions.
func (a *CampaignAccess) Inventory(ctx context.Context, token string, publisher ID, action string, use func(context.Context, *sql.Tx, Principal) error) error {
	if action != "inventory.read" && action != "inventory.publish" {
		return ErrHidden
	}
	return a.withGrant(ctx, token, "publisher", "supply", publisher, action, use)
}

func (a *CampaignAccess) withGrant(ctx context.Context, token, scope, target string, owner ID, action string, use func(context.Context, *sql.Tx, Principal) error) error {
	session, ok := a.sessions[sha256.Sum256([]byte(token))]
	if !ok || !time.Now().Before(session.Expires) {
		return ErrUnauthenticated
	}
	p := session.Subject
	if p.Service || use == nil {
		return ErrHidden
	}
	for _, g := range session.Grants {
		if !Eligible(p, g, scope, owner, action) {
			continue
		}
		return a.fence.WithWrite(ctx, target, p, func(tx *sql.Tx, _ ID) error {
			if err := a.authorize(ctx, p, g); err != nil {
				return err
			}
			if !time.Now().Before(session.Expires) {
				return ErrUnauthenticated
			}
			return use(ctx, tx, p)
		})
	}
	return ErrHidden
}

func (a *CampaignAccess) authorize(ctx context.Context, p Principal, g Binding) error {
	var ok int
	err := a.fence.identity.QueryRowContext(ctx, `SELECT 1 FROM tenant t
 JOIN membership m ON m.tenant_id=t.tenant_id
 JOIN principal u ON u.tenant_id=t.tenant_id AND u.id=m.principal_id
 JOIN organization home ON home.tenant_id=t.tenant_id AND home.id=m.organization_id
 JOIN role_binding b ON b.tenant_id=t.tenant_id AND b.membership_id=m.id
 JOIN organization target ON target.tenant_id=t.tenant_id AND target.id=b.scope_id
 WHERE t.tenant_id=? AND t.epoch=? AND m.id=? AND u.id=? AND u.kind='human'
 AND home.id=? AND home.kind=? AND b.role_name=? AND b.scope_type=?
 AND target.id=? AND target.kind=b.scope_type AND target.revoked_at IS NULL
 AND m.revoked_at IS NULL AND u.revoked_at IS NULL AND home.revoked_at IS NULL AND b.revoked_at IS NULL
 LIMIT 1`, p.Tenant[:], p.Epoch, p.Membership[:], p.Actor[:], p.Organization[:], p.Kind, g.Role, g.Scope, g.Target[:]).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrHidden
	}
	if err != nil {
		return ErrUnavailable
	}
	return nil
}
