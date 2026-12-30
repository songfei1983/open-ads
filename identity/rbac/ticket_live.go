//go:build qualitylive

package rbac

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

// Ticket authenticates a synthetic session. The trusted callback must lock the
// same ticket in supply and verify its ownership against p.ReadGrant before use.
// Generic Eligible and Inventory do not grant quality actions.
func (a *CampaignAccess) Ticket(ctx context.Context, token string, id ID, action string, use func(context.Context, *sql.Tx, Principal) error) error {
	s, ok := a.sessions[sha256.Sum256([]byte(token))]
	if !ok || !time.Now().Before(s.Expires) {
		return ErrUnauthenticated
	}
	p := s.Subject
	if p.Service || use == nil || id == (ID{}) {
		return ErrHidden
	}
	for _, g := range s.Grants {
		if !ticketBinding(p, g, action) {
			continue
		}
		p.ReadGrant = g
		return a.fence.WithWrite(ctx, "supply", p, func(tx *sql.Tx, _ ID) error {
			if err := a.authorize(ctx, p, g); err != nil {
				return err
			}
			if err := a.ticketGrant(ctx, p, id, action); err != nil {
				return err
			}
			if !time.Now().Before(s.Expires) {
				return ErrUnauthenticated
			}
			return use(ctx, tx, p)
		})
	}
	return ErrHidden
}

func ticketBinding(p Principal, g Binding, action string) bool {
	if g.Target != p.Organization || g.Scope != p.Kind {
		return false
	}
	switch action {
	case "quality.ticket.appeal":
		return g.Role == "publisher_operator" && g.Scope == "publisher"
	case "quality.ticket.decide", "quality.ticket.close":
		return g.Role == "reviewer" && g.Scope == "advertiser"
	default:
		return false
	}
}

func (a *CampaignAccess) ticketGrant(ctx context.Context, p Principal, id ID, action string) error {
	g := p.ReadGrant
	var one int
	err := a.fence.identity.QueryRowContext(ctx, `SELECT 1 FROM synthetic_ticket_grant q
 JOIN role_binding b ON b.tenant_id=q.tenant_id AND b.id=q.binding_id
 JOIN tenant t ON t.tenant_id=q.tenant_id AND t.epoch=q.epoch
 WHERE q.tenant_id=? AND q.ticket_id=? AND q.action_key=? AND q.epoch=?
 AND b.membership_id=? AND b.role_name=? AND b.scope_type=? AND b.scope_id=?
 AND b.revoked_at IS NULL AND q.revoked_at IS NULL LIMIT 1`,
		p.Tenant[:], id[:], action, p.Epoch, p.Membership[:], g.Role, g.Scope, g.Target[:]).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrHidden
	}
	if err != nil {
		return ErrUnavailable
	}
	return nil
}
