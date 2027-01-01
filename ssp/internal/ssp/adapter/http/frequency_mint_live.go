//go:build frequencylive

package http

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

// pinFrequencyMint binds one isolated server before use. Only expiry and
// ciphertext digest are generated here. Never retry an ambiguous registration.
func (s *Server) pinFrequencyMint(plan render.FrequencyScope) *render.FrequencyScope {
	var confirmed render.FrequencyScope
	var attempted atomic.Bool
	s.registerMint = func(ctx context.Context, c token.EventClaims, sealed string) error {
		scope := plan
		scope.Expected.ExpiresAt = c.ExpiresAt
		if s.tracker == nil || !plan.Expected.ExpiresAt.IsZero() || plan.TokenDigest != ([32]byte{}) || c.Reservation == "" || c.DSPEndpointID == "" || scope.Expected != c || !attempted.CompareAndSwap(false, true) {
			return errors.New("unbound or previously attempted frequency mint")
		}
		scope.TokenDigest = sha256.Sum256([]byte(sealed))
		if err := s.tracker.RegisterFrequency(ctx, scope, sealed, time.Now); err != nil {
			return err
		}
		if time.Now().After(scope.LatestIssue) {
			return errors.New("frequency issue window closed")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		confirmed = scope
		return nil
	}
	return &confirmed
}
