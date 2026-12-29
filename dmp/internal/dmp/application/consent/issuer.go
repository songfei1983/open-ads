// Package consent owns DMP decision issuance. No production adapter is enabled.
package consent

import (
	"context"
	"crypto/ed25519"
	"errors"
	"github.com/songfei1983/open-ads/identity"
	"time"
)

var ErrDenied = errors.New("consent unavailable or denied")

// Authority is provisioned for one tenant and signing key. The application
// adapter supplies a fresh, locked grant for this exact request scope.
type Authority struct {
	tenant, keyID string
	key           ed25519.PrivateKey
	now           func() time.Time
	active        func(context.Context, identity.ConsentScope, func(time.Time) error) error
}

// Issue never returns a signature after an uncertain grant check. Recipients
// must separately perform online admission and finalize at every use.
func (a *Authority) Issue(ctx context.Context, s identity.ConsentScope) (identity.ConsentDecision, []byte, error) {
	var d identity.ConsentDecision
	if a == nil || a.active == nil || a.now == nil || len(a.key) != ed25519.PrivateKeySize || s.Tenant != a.tenant || s.KeyID != a.keyID {
		return d, nil, ErrDenied
	}
	if identity.Normalize(s.SubjectRef) != s.SubjectRef || identity.Default().Validate(s.SubjectRef) != nil {
		return d, nil, ErrDenied
	}
	return a.issue(ctx, s)
}

func (a *Authority) issue(ctx context.Context, s identity.ConsentScope) (identity.ConsentDecision, []byte, error) {
	var d identity.ConsentDecision
	var sig []byte
	err := a.active(ctx, s, func(expiry time.Time) error {
		now := a.now().UTC()
		end := now.Add(time.Minute)
		if expiry.Before(end) {
			end = expiry.UTC()
		}
		d = identity.ConsentDecision{ConsentScope: s, SchemaVersion: 1, Issuer: "dmp", Decision: "allow", IssuedAt: now, ExpiresAt: end}
		input := d.SigningInput()
		if input == nil {
			return ErrDenied
		}
		sig = ed25519.Sign(a.key, input)
		return nil
	})
	if err != nil || ctx.Err() != nil || sig == nil || !d.MatchesIdentityClaims(s, a.now(), d.ExpiresAt) {
		return identity.ConsentDecision{}, nil, ErrDenied
	}
	return d, sig, nil
}
