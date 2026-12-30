package quality

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
)

// Release is a complete local fixture from trusted assembly, never from a bid.
// Sellers maps approved advertising systems to their own sellers.json contents.
type Release struct {
	Scope           Scope
	Host            string
	Version         uint64
	Evidence        Ref
	AsOf, ExpiresAt time.Time
	Ads             string
	Sellers         map[string]string
	Exception       Exception
}

// Exception can require additional review only. Version pins the entire release.
type Exception struct {
	Scope   Scope
	Version uint64
	Ticket  Ref
	Reason  string
	Until   time.Time
}

func (x Exception) valid(r Release, now time.Time) bool {
	return x == (Exception{}) || x.Scope == r.Scope && x.Version == r.Version && x.Ticket != (Ref{}) &&
		x.Reason == "ownership_review" && now.Before(x.Until) && !x.Until.After(r.ExpiresAt)
}

// LocalSource returns immutable, versioned synthetic documents for one site.
// The caller controls refresh cadence. Never call Refresh in the auction.
type LocalSource func(context.Context) (Release, error)

type Site struct {
	scope   Scope
	host    string
	path    []schain.Node
	load    LocalSource
	refresh sync.Mutex
	running chan struct{}
	high    uint64
	current atomic.Pointer[revision]
}
type revision struct {
	SupplyCache
	exception Exception
}

func NewSite(scope Scope, host string, path []schain.Node, load LocalSource) *Site {
	if len(path) > 16 {
		path = nil
	}
	return &Site{scope: scope, host: host, path: slices.Clone(path), load: load, running: make(chan struct{}, 1)}
}

func (s *Site) Check(scope Scope, r schain.Report, now time.Time) Finding {
	v := s.current.Load()
	if v == nil {
		return Finding{State: Unverified}
	}
	f := v.Check(scope, r, now)
	if f.State != Unverified && now.Before(v.exception.Until) {
		f.Exception = v.exception
		f.ExpiresAt = v.exception.Until
	}
	return f
}

var errUnavailable = errors.New("no fresh trusted supply snapshot")

// A failed refresh invalidates the old snapshot but never lowers the version fence.
// At most one outstanding source read, even if a provider ignores cancellation.
func (s *Site) Refresh(parent context.Context, now time.Time) error {
	if !s.refresh.TryLock() {
		return errUnavailable
	}
	defer s.refresh.Unlock()
	ctx, cancel := context.WithTimeout(parent, 250*time.Millisecond)
	defer cancel()
	r, err := s.read(ctx)
	if err == nil && r.Version > s.high && s.accept(r, now) {
		m, ok := parseRelease(r, s.path)
		if ok && ctx.Err() == nil {
			s.high = r.Version
			s.current.Store(&revision{verifiedSnapshot(m), r.Exception})
			return nil
		}
	}
	s.current.Store(nil)
	return errUnavailable
}

func (s *Site) read(ctx context.Context) (Release, error) {
	if s.load == nil || ctx.Err() != nil {
		return Release{}, errUnavailable
	}
	select {
	case s.running <- struct{}{}:
	default:
		return Release{}, errUnavailable
	}
	done := make(chan Release, 1)
	go func() {
		r, err := s.load(ctx)
		<-s.running
		if err != nil {
			r = Release{}
		}
		done <- r
	}()
	select {
	case r := <-done:
		return r, nil
	case <-ctx.Done():
		return Release{}, errUnavailable
	}
}

func (s *Site) accept(r Release, now time.Time) bool {
	f := Finding{Scope: r.Scope, State: Authorized, Version: r.Version, Evidence: r.Evidence, AsOf: r.AsOf, ExpiresAt: r.ExpiresAt}
	return f.valid(s.scope, now) && s.host == r.Host && localDomain(s.host) && len(s.path) > 0 && r.Exception.valid(r, now)
}
