//go:build frequencylive

package render

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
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
	Upper, LatestIssue time.Time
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
		var gate *ledger.Gate
		defer func() { gate.Close() }()
		// The tracker invokes this only after token authentication. Take the
		// authority lock before sampling the single acceptance timestamp.
		lockedClock := func(ctx context.Context) time.Time {
			var err error
			gate, err = db.LockFrequency(ctx, scope.opportunity())
			if err != nil {
				return time.Time{}
			}
			return clock()
		}
		t.handle(w, r, token.AudienceEvent, lockedClock, func(c token.EventClaims, req impressionRequest, at time.Time) Impressions {
			c.ExpiresAt = c.ExpiresAt.UTC()
			expected := scope.Expected
			expected.ExpiresAt = expected.ExpiresAt.UTC()
			if c != expected || req.EventID != c.EventKey() || sha256.Sum256([]byte(req.EventToken)) != scope.TokenDigest || c.ExpiresAt.After(scope.Upper) {
				return nil
			}
			return ledger.FrequencyRecorder{Gate: gate, Accepted: at}
		})
	})
	return mux
}

func (s FrequencyScope) opportunity() ledger.Opportunity {
	c := s.Expected
	c.ExpiresAt = c.ExpiresAt.UTC()
	raw, err := json.Marshal(c)
	if err != nil {
		return ledger.Opportunity{}
	}
	return ledger.Opportunity{Tenant: c.TenantID, ID: s.Opportunity, Hold: s.Hold, Binding: s.TokenDigest, Scope: sha256.Sum256(raw),
		Source:     ledger.SourceEventKey(c.TenantID, c.AuctionID, c.BidID, c.ImpID, ledger.EventTypeImpression, 1),
		Generation: s.Generation, Policy: s.Policy, Deadline: c.ExpiresAt, Latest: s.LatestIssue.UTC(), Upper: s.Upper.UTC()}
}

var errScope = errors.New("invalid synthetic frequency scope")

func (t Tracker) RegisterFrequency(ctx context.Context, s FrequencyScope, sealed string, clock func() time.Time) error {
	db, ok := t.Store.(*ledger.Store)
	if !ok || db == nil || clock == nil || t.Codec == nil || s.Expected.TenantID != t.TenantID || sha256.Sum256([]byte(sealed)) != s.TokenDigest {
		return errScope
	}
	var c token.EventClaims
	s.Expected.ExpiresAt = s.Expected.ExpiresAt.UTC()
	if t.Codec.Open(token.AudienceEvent, sealed, &c) != nil || c != s.Expected || c.AuctionID == "" || c.ImpID == "" || c.BidID == "" {
		return errScope
	}
	return db.RegisterFrequency(ctx, s.opportunity(), clock().UTC())
}

func (t Tracker) SealFrequency(ctx context.Context, s FrequencyScope, clock func() time.Time) (ledger.Terminal, error) {
	db, ok := t.Store.(*ledger.Store)
	if !ok || db == nil || s.Expected.TenantID != t.TenantID {
		return ledger.Terminal{}, errScope
	}
	return db.SealFrequency(ctx, s.opportunity(), clock)
}
