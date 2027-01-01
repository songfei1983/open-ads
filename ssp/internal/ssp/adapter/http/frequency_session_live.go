//go:build frequencylive && frequencybridge && consentlive && budgetpair

package http

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	proof "github.com/songfei1983/open-ads/identity/frequencyproof"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
)

// FrequencySession exposes only the one-shot auction and its guarded tracker.
// The proof reader stays on the trusted assembly side, outside the HTTP mux.
type FrequencySession struct {
	http.Handler
	tracker    *render.Tracker
	key        ed25519.PrivateKey
	registered atomic.Pointer[render.FrequencyScope]
}

func (s *FrequencySession) Registration() (ed25519.PublicKey, proof.Scope, error) {
	scope := s.registered.Load()
	if scope == nil {
		return nil, proof.Scope{}, errors.New("not published")
	}
	pin, err := scope.Registration(proof.ID{1})
	return s.key.Public().(ed25519.PublicKey), pin, err
}

func (s *FrequencySession) Terminal(ctx context.Context) ([]byte, error) {
	scope := s.registered.Load()
	if scope == nil {
		return nil, errors.New("not published")
	}
	return s.tracker.SignTerminal(ctx, *scope, proof.ID{1}, s.key)
}

func (s *FrequencySession) impression(w http.ResponseWriter, r *http.Request) {
	scope := s.registered.Load()
	if scope == nil {
		w.WriteHeader(403)
		return
	}
	s.tracker.FrequencyHandler(*scope, time.Now).ServeHTTP(w, r)
}
