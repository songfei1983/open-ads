//go:build consentlive && !frequencylive

package consent

import (
	"context"
	"database/sql"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

func frequencyEnd(context.Context, *sql.Tx, identity.ConsentScope, bool) (time.Time, error) {
	return time.Time{}, ErrDenied
}
