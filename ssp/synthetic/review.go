//go:build inventorylive && consentlive && qualitylive

package synthetic

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

// PaidReview is for the private observer only. The caller must independently
// reconcile the DMP receipt before supplying the confirmed frame digest.
func PaidReview(db *sql.DB, f identity.BrandFrame, seat [16]byte, bid string) func(context.Context, [16]byte, string) error {
	open := quality.BindReviewSource(db, f, seat, bid)
	return func(ctx context.Context, event [16]byte, digest string) error { return open(ctx, event, digest) }
}

func PaidTickets(access *rbac.CampaignAccess) http.Handler { return quality.TicketHandler(access) }
