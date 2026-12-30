//go:build qualitylive

package quality

import (
	"context"
	"database/sql"
	"errors"

	"github.com/songfei1983/open-ads/identity/rbac"
)

// ApplyTicket accepts only a credential, a ticket key and a domain command.
// A receipt is returned only after commit. On ErrCommitUnknown reconcile by
// looking up the receipt under fresh authorization before retrying a write.
func ApplyTicket(ctx context.Context, access *rbac.CampaignAccess, token string, id Ref, c Transition) (uint64, error) {
	return ticketReceipt(ctx, access, token, id, c, false)
}

// LookupTicketReceipt reauthorizes the original command after a lost response.
// Absence and conflict are indistinguishable. Neither permits another write.
func LookupTicketReceipt(ctx context.Context, access *rbac.CampaignAccess, token string, id Ref, c Transition) (uint64, error) {
	return ticketReceipt(ctx, access, token, id, c, true)
}

func ticketReceipt(ctx context.Context, access *rbac.CampaignAccess, token string, id Ref, c Transition, lookupOnly bool) (uint64, error) {
	if access == nil || !c.valid() || c.Version+1 != uint64(c.To) {
		return 0, rbac.ErrHidden
	}
	action := map[Stage]string{Decided: "quality.ticket.decide", Appealed: "quality.ticket.appeal", Closed: "quality.ticket.close"}[c.To]
	err := access.Ticket(ctx, token, rbac.ID(id), action, func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
		return storeAction(ctx, tx, p, id, c, lookupOnly)
	})
	if err != nil {
		return 0, err
	}
	return c.Version + 1, nil
}

func storeAction(ctx context.Context, tx *sql.Tx, p rbac.Principal, id Ref, c Transition, lookupOnly bool) error {
	var version uint64
	err := tx.QueryRowContext(ctx, `SELECT q.version FROM synthetic_ticket q
 JOIN property s ON s.tenant_id=q.tenant_id AND s.property_id=q.property_id AND s.publisher_id=q.publisher_id
 JOIN publisher pub ON pub.tenant_id=q.tenant_id AND pub.publisher_id=q.publisher_id
 JOIN tenant t ON t.tenant_id=q.tenant_id
 WHERE q.tenant_id=? AND q.ticket_id=? AND t.status='active'
 AND s.status='active' AND s.published_version=s.version
 AND pub.status='active' AND pub.published_version=pub.version
 AND IF(?,q.publisher_id,q.advertiser_id)=? FOR UPDATE`, p.Tenant[:], id[:], c.To == Appealed, p.Organization[:]).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return rbac.ErrHidden
	}
	if err != nil {
		return rbac.ErrUnavailable
	}

	// Stage encodes the resulting version. Compare the whole immutable receipt,
	// even when later transitions have already closed the ticket.
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT version=? AND result=? AND evidence=? AND actor=? AND membership=? AND epoch=?
 FROM synthetic_ticket_action WHERE tenant_id=? AND ticket_id=? AND request_id=? FOR UPDATE`,
		c.Version+1, c.Result, c.Evidence[:], p.Actor[:], p.Membership[:], p.Epoch, p.Tenant[:], id[:], c.Key[:]).Scan(&same)
	switch {
	case err == nil && same:
		return nil
	case err == nil:
		return rbac.ErrHidden
	case !errors.Is(err, sql.ErrNoRows):
		return rbac.ErrUnavailable
	case lookupOnly || version != c.Version:
		return rbac.ErrHidden
	}
	// The action trigger advances the version atomically. Actor uniqueness
	// enforces separation between the two reviewers and appellant.
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_ticket_action
 (tenant_id,ticket_id,version,result,request_id,evidence,actor,membership,epoch)
 VALUES (?,?,?,?,?,?,?,?,?)`, p.Tenant[:], id[:], c.Version+1, c.Result, c.Key[:], c.Evidence[:], p.Actor[:], p.Membership[:], p.Epoch)
	if err != nil {
		return rbac.ErrUnavailable
	}
	return nil
}
