//go:build inventorylive || (frequencylive && frequencybridge && consentlive && budgetpair)

package ledger

import (
	"context"
	"time"
)

type RoutedOutbox struct {
	*Store
	Seat, Publisher, Placement, Creative string
}

func (r RoutedOutbox) ClaimDue(ctx context.Context, now time.Time, limit int, lease time.Duration) ([]OutboxItem, error) {
	return r.claimDue(ctx, now, limit, lease, []any{r.Seat, r.Publisher, r.Placement, r.Creative})
}
