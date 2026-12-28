package lease

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
)

// ValkeyReserver adapts ValkeyBudgetAllocator to the Reserver interface the
// bidder decisioner consumes. The process keeps the identity of the leases it
// installed; budget amounts are authoritative in Valkey, never locally cached.
// The lease supervisor in the service entrypoint installs and renews grants.
type ValkeyReserver struct {
	allocator     *ValkeyBudgetAllocator
	leaseTTL      time.Duration
	settlementTTL time.Duration
	operationTTL  time.Duration
	metrics       *observability.Metrics

	mu     sync.Mutex
	grants map[string]LeaseGrant
}

// BidReserveTimeout bounds a DSP budget operation even without a caller deadline.
const BidReserveTimeout = 25 * time.Millisecond

// NewValkeyReserver wraps an allocator. leaseTTL defines how long installed
// leases survive without renewal, settlementTTL how long reservations must be
// settleable after a bid, and callTTL bounds each Valkey round trip.
func NewValkeyReserver(allocator *ValkeyBudgetAllocator, leaseTTL, settlementTTL, callTTL time.Duration, metrics *observability.Metrics) (*ValkeyReserver, error) {
	if allocator == nil {
		return nil, errors.New("valkey allocator is required")
	}
	if leaseTTL <= 2*callTTL || settlementTTL <= 0 {
		return nil, errors.New("valkey reserver TTLs are invalid")
	}
	return &ValkeyReserver{
		allocator:     allocator,
		leaseTTL:      leaseTTL,
		settlementTTL: settlementTTL,
		operationTTL:  callTTL,
		metrics:       metrics,
		grants:        make(map[string]LeaseGrant),
	}, nil
}

// InstallLease installs a new owned lease or, when the scope is already owned,
// only extends its expiry so in-flight holds are preserved. Amounts come from
// the supervisor's database view; field drift repair is stage-two work.
func (r *ValkeyReserver) InstallLease(ctx context.Context, grant LeaseGrant) error {
	if grant.ScopeID == "" || grant.LeaseID == "" || grant.Available < 0 || grant.Held != 0 || grant.ExpiresAt.IsZero() {
		return ErrInvalidLease
	}
	r.mu.Lock()
	_, installed := r.grants[grant.ScopeID]
	// Refresh the local snapshot (in particular ExpiresAt) on every renewal;
	// only the Valkey key TTL alone would leave stale local expiry state.
	r.grants[grant.ScopeID] = grant
	r.mu.Unlock()
	if installed {
		return r.renew(ctx, grant.ScopeID, grant.ExpiresAt)
	}
	return r.allocator.Install(ctx, grant)
}

func (r *ValkeyReserver) renew(ctx context.Context, scopeID string, expiresAt time.Time) error {
	r.mu.Lock()
	leaseID := r.grants[scopeID].LeaseID
	r.mu.Unlock()
	return r.allocator.RenewLease(ctx, scopeID, leaseID, expiresAt)
}

// InstallRuntimeGrants publishes a complete pair only after both durable grants
// have been checked in Valkey. Missing keys after an uncertain attempt stay cold.
func (r *ValkeyReserver) InstallRuntimeGrants(ctx context.Context, grants []LeaseGrant, allowCreate []bool) error {
	if len(grants) != 2 || len(allowCreate) != 2 {
		return ErrInvalidLease
	}
	for i, grant := range grants {
		if err := r.allocator.InstallRuntime(ctx, grant, allowCreate[i]); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, grant := range grants {
		r.grants[grant.ScopeID] = grant
	}
	return nil
}

// RefreshRuntimeGrants updates the process view only after remote renewal.
func (r *ValkeyReserver) RefreshRuntimeGrants(ctx context.Context, grants []LeaseGrant) error {
	if err := r.allocator.RefreshRuntime(ctx, grants); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, grant := range grants {
		r.grants[grant.ScopeID] = grant
	}
	return nil
}

// ReserveForBid atomically holds budget within the request and operation deadlines.
func (r *ValkeyReserver) ReserveForBid(ctx context.Context, id string, demands []Demand, now time.Time) (Reservation, error) {
	if err := ctx.Err(); err != nil {
		return Reservation{}, err
	}
	if len(demands) == 0 {
		return Reservation{}, ErrInvalidReservation
	}
	r.mu.Lock()
	grants := make(map[string]LeaseGrant, len(demands))
	for _, demand := range demands {
		if grant, ok := r.grants[demand.ScopeID]; ok {
			if leaseExpired(grant, now) {
				r.mu.Unlock()
				return Reservation{}, ErrInsufficientBudget
			}
			grants[demand.ScopeID] = grant
		}
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, r.operationTTL)
	defer cancel()
	// The settlement window must outlive the reservation so win/loss notices
	// can always find the booked risk.
	started := time.Now()
	reservation, err := r.allocator.Reserve(ctx, id, demands, grants, now.Add(r.settlementTTL))
	if r.metrics != nil {
		r.metrics.ObserveBudgetReservation(time.Since(started), err)
	}
	return reservation, err
}

// Settle satisfies lease.Reserver for the notice endpoints.
func (r *ValkeyReserver) Settle(id string, outcome Outcome, actual domain.Micros, now time.Time) (Reservation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), r.operationTTL)
	defer cancel()
	reservation, err := r.allocator.LoadReservation(ctx, id)
	if err != nil {
		return Reservation{}, err
	}
	return r.allocator.Settle(ctx, reservation, outcome, actual, now)
}

// AvailableForBid reports the live Valkey balance of an
// owned scope; scopes this instance does not own report zero (fail-closed).
func (r *ValkeyReserver) AvailableForBid(ctx context.Context, scopeID string, now time.Time) (domain.Micros, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	r.mu.Lock()
	grant, ok := r.grants[scopeID]
	r.mu.Unlock()
	if !ok || leaseExpired(grant, now) {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.operationTTL)
	defer cancel()
	started := time.Now()
	available, err := r.allocator.ScopeAvailable(ctx, scopeID, grant.LeaseID)
	if r.metrics != nil {
		r.metrics.ObserveBudgetAvailability(time.Since(started), err)
	}
	if err != nil {
		return 0, err
	}
	return max(available, 0), nil
}

func leaseExpired(grant LeaseGrant, now time.Time) bool {
	return grant.ExpiresAt.IsZero() || grant.ExpiresAt.UnixMilli() <= now.UnixMilli()
}
