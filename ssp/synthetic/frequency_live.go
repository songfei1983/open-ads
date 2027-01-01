//go:build frequencylive && frequencybridge && consentlive && budgetpair

package synthetic

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	adapter "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
)

type FrequencyAuction = adapter.FrequencyAuction
type FrequencySession = adapter.FrequencySession

// DrainFrequency sends the tenant's original persisted notices using the SSP sender.
func DrainFrequency(ctx context.Context, db *sql.DB, tenant string, client *http.Client, key []byte, now time.Time) (int, error) {
	store, err := ledger.NewStore(db, tenant)
	if err != nil {
		return 0, err
	}
	route := ledger.RoutedOutbox{Store: store, Seat: "02000000000000000000000000000000", Publisher: "018f7a3b2c9d7e1fa3b4c5d6e7f89001", Placement: "018f7a3b2c9d7e1fa3b4c5d6e7f89005", Creative: "018f7a3b2c9d7e1fa3b4c5d6e7f89008"}
	sender := ledger.Sender{Store: route, Client: client, SigningSecret: key, Now: func() time.Time { return now }}
	return sender.Drain(ctx)
}
