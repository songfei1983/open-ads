//go:build frequencylive

package render

import (
	"crypto/sha256"
	"net/http"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

// FrequencyScope is supplied by trusted synthetic assembly, never by the SDK.
// Upper bounds token expiry; it does not extend the signed validity interval.
type FrequencyScope struct {
	Expected           token.EventClaims
	TokenDigest        [32]byte
	Opportunity        [16]byte
	Hold               [32]byte
	Generation, Policy uint64
	Upper              time.Time
}

// FrequencyHandler is deliberately separate from the normal router.
func (t Tracker) FrequencyHandler(scope FrequencyScope, clock func() time.Time) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sdk/v1/impressions", func(w http.ResponseWriter, r *http.Request) {
		db, ok := t.Store.(*ledger.Store)
		if !ok || db == nil || clock == nil {
			w.WriteHeader(503)
			return
		}
		t.handle(w, r, token.AudienceEvent, clock, func(c token.EventClaims, req impressionRequest, at time.Time) Impressions {
			c.ExpiresAt = c.ExpiresAt.UTC()
			expected := scope.Expected
			expected.ExpiresAt = expected.ExpiresAt.UTC()
			if c != expected || req.EventID != c.EventKey() || sha256.Sum256([]byte(req.EventToken)) != scope.TokenDigest || c.ExpiresAt.After(scope.Upper) {
				return nil
			}
			return ledger.FrequencyRecorder{Store: db, Tenant: c.TenantID, Opportunity: scope.Opportunity, Hold: scope.Hold,
				Generation: scope.Generation, Policy: scope.Policy, Binding: scope.TokenDigest, Accepted: at, Deadline: c.ExpiresAt}
		})
	})
	return mux
}
