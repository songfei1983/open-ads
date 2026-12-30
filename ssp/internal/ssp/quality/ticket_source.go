//go:build qualitylive && consentlive

package quality

import (
	"context"
	"database/sql"
	"encoding/hex"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/rbac"
)

// BindReviewSource pins an independently trusted snapshot at assembly. Keep
// this writer private to the synthetic observer, never the ticket HTTP client.
// One impression opens at most one case. Action evidence is separate.
func BindReviewSource(db *sql.DB, f identity.BrandFrame, dsp Ref, bid string) func(context.Context, Ref, string) error {
	digest := f.Digest()
	return func(ctx context.Context, event Ref, observed string) error {
		if db == nil || event == (Ref{}) || observed != digest || !reviewable(f) || dsp == (Ref{}) || bid == "" || len(bid) > 128 {
			return rbac.ErrHidden
		}
		// One statement binds the event, immutable payable entry and outbox.
		// The 16-byte reference commits to the release and source, not client input.
		result, err := db.ExecContext(ctx, `INSERT INTO synthetic_ticket
 (tenant_id,ticket_id,property_id,publisher_id,advertiser_id,evidence,rule_version,policy_version,version)
 SELECT e.tenant_id,e.event_id,e.property_id,e.publisher_id,?,
 UNHEX(LEFT(SHA2(CONCAT('open-ads/review/v1/',?,HEX(e.event_id),HEX(l.entry_id),HEX(e.source_event_key)),256),32)),?,?,1
 FROM ssp_delivery_event e
 JOIN property p ON p.tenant_id=e.tenant_id AND p.property_id=e.property_id AND p.publisher_id=e.publisher_id
 JOIN publisher_payable_ledger l ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id
 AND l.publisher_id=e.publisher_id AND l.entry_type='billable' AND BINARY l.auction_id=e.auction_id AND l.imp_id=e.imp_id
 AND l.currency=e.currency AND l.amount_micros=e.amount_micros
 JOIN ssp_billable_outbox o ON o.tenant_id=e.tenant_id AND o.event_id=e.event_id AND o.source_event_key=e.source_event_key
 AND BINARY o.auction_id=e.auction_id AND BINARY o.bid_id=e.bid_id AND o.imp_id=e.imp_id AND o.dsp_id=e.dsp_id
 AND o.amount_micros=e.amount_micros AND o.currency=e.currency
 WHERE e.tenant_id=? AND e.event_id=? AND e.property_id=? AND BINARY e.auction_id=? AND BINARY e.imp_id='1'
 AND e.dsp_id=? AND BINARY e.bid_id=? AND e.event_type='impression' AND p.status='active' AND p.version=p.published_version`,
			f.Advertiser[:], digest, f.Supply, f.Policy, f.Tenant[:], event[:], f.Property[:], hex.EncodeToString(f.Auction[:]), dsp[:], bid)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return rbac.ErrHidden
		}
		return nil
	}
}

func reviewable(f identity.BrandFrame) bool {
	for _, id := range [][16]byte{f.Advertiser, f.Auction, f.Tenant, f.Property} {
		if id == ([16]byte{}) {
			return false
		}
	}
	return f.Outcome == "review" && f.Imp == ([16]byte{15: 1}) && time.Now().Before(f.Until) && f.Content > 0 && f.Supply > 0 && f.Classification > 0 && f.Policy > 0
}
