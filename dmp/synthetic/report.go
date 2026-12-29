//go:build consentlive && reportlive

// Package synthetic provides a local-only adapter to DMP consent.
package synthetic

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/application/consent"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/valkey"
	"github.com/songfei1983/open-ads/identity"
)

type Attribution struct {
	a       *consent.Synthetic
	cache   *valkey.Client
	scope   identity.ConsentScope
	deliver func([]byte) error
}

func NewAttribution(ctx context.Context, db *sql.DB, addr, password, tenant, advertiser string, deliver func([]byte) error) (*Attribution, error) {
	if deliver == nil {
		return nil, consent.ErrDenied
	}
	var seed [32]byte
	rand.Read(seed[:])
	v := &valkey.Client{Address: addr, Password: password, Timeout: time.Second}
	a, err := consent.NewSynthetic(db, v, tenant, "report-v1", seed[:])
	if err != nil {
		return nil, err
	}
	g := &Attribution{a: a, cache: v, deliver: deliver, scope: orderFixture(tenant, advertiser)}
	if err = a.Recover(ctx); err != nil {
		return nil, errors.Join(err, v.Close())
	}
	return g, nil
}
func (g *Attribution) Close() error { return g.cache.Close() }
func (g *Attribution) bound(body []byte) identity.ConsentScope {
	s := g.scope
	s.NormalizedDigest = fmt.Sprintf("%x", sha256.Sum256(body))
	return s
}
func (g *Attribution) Grant(ctx context.Context, body []byte) error {
	if g.scope.Purpose == "measurement" {
		return g.a.GrantMeasurement(ctx, g.bound(body))
	}
	return g.a.GrantReport(ctx, g.bound(body))
}
func (g *Attribution) Send(ctx context.Context, body []byte) error {
	dispatch, err := g.Prepare(ctx, body)
	if err != nil {
		return err
	}
	return dispatch(ctx)
}

// Prepare captures the exact body. The returned dispatch rechecks live state.
func (g *Attribution) Prepare(ctx context.Context, body []byte) (func(context.Context) error, error) {
	if g.deliver == nil {
		return nil, consent.ErrDenied
	}
	data := append([]byte(nil), body...)
	return g.a.PrepareReport(ctx, g.bound(data), func() error { return g.deliver(data) })
}

// Measurement binds a distinct destination, campaign, metric contract and TTL.
// The parent owns the cache connection and must outlive this view.
func (g *Attribution) Measurement(campaign string, deliver func([]byte) error) *Attribution {
	s := g.scope
	s.Purpose, s.Recipient = "measurement", "local-analytics"
	// The logical sink is pinned by DMP. Only the configured campaign varies.
	s.RequestBinding = "metrics/v1/USD/7d/" + s.RequestBinding + "/" + campaign
	return &Attribution{a: g.a, cache: g.cache, scope: s, deliver: deliver}
}

// Withdraw does not acknowledge an ambiguous or incomplete drain.
func (g *Attribution) Withdraw(ctx context.Context) (bool, error) {
	if err := g.a.BeginDeny(ctx, g.scope.SubjectRef); err != nil {
		return false, err
	}
	return g.a.Drained(ctx, g.scope.SubjectRef)
}

// Unlink polls one previously bound order digest. Idle is not a receipt.
func (g *Attribution) Unlink(ctx context.Context, digest [32]byte, key ed25519.PublicKey, exchange func(context.Context, string, string, bool) ([]byte, error)) error {
	s := g.scope
	s.NormalizedDigest = fmt.Sprintf("%x", digest)
	return g.a.Unlink(ctx, s, key, exchange)
}

func orderFixture(tenant, advertiser string) identity.ConsentScope {
	return identity.ConsentScope{Tenant: tenant, SubjectRef: fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-report/v1/"+tenant+"/"+advertiser))), Provider: "synthetic", Purpose: "attribution", Region: "test", Recipient: "dsp-report", PolicyVersion: 1, ConsentRevision: 1, DenyEpoch: 1, KeyID: "report-v1", RequestBinding: "order/" + advertiser}
}

// UnlinkTarget independently binds the receiver's configured fixture to epoch 2.
func UnlinkTarget(tenant, advertiser [16]byte, digest [32]byte) string {
	s := orderFixture(fmt.Sprintf("%x", tenant), fmt.Sprintf("%x", advertiser))
	s.NormalizedDigest = fmt.Sprintf("%x", digest)
	return consent.OrderTarget(s)
}
