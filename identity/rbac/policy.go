// Package rbac defines the synthetic v2 policy. No production routes use it.
package rbac

import (
	"context"
	"errors"
	"slices"
)

type ID [16]byte

// Principal is resolved from a verified human session and a live membership.
type Principal struct {
	Tenant, Actor, Membership, Organization ID
	Kind                                    string // membership organization kind
	Epoch                                   uint64
	ReadGrant                               Binding
	Service                                 bool
}

func (p Principal) valid() bool {
	return p.Tenant != (ID{}) && p.Actor != (ID{}) && p.Membership != (ID{}) && p.Organization != (ID{}) && p.Epoch > 0 &&
		(p.Kind == "agency" || p.Kind == "advertiser" || p.Kind == "publisher")
}

type Binding struct {
	Role, Scope string
	Target      ID
}

// Eligible checks one trusted, active membership binding. It cannot approve a
// transaction: writes additionally require a live fence, audit and separation of duties.
func Eligible(p Principal, g Binding, scope string, target ID, action string) bool {
	if !p.valid() || target == (ID{}) || g.Scope != scope || g.Target != target {
		return false
	}
	rule, ok := rules[g.Role]
	if !ok || rule.scope != scope || !slices.Contains(rule.actions, action) {
		return false
	}
	switch g.Role {
	case "tenant_admin":
		return target == p.Tenant
	case "agency_operator":
		return p.Kind == "agency"
	case "advertiser_operator", "publisher_operator":
		return p.Kind == scope && target == p.Organization
	default:
		return true
	}
}

type rule struct {
	scope   string
	actions []string
}

var rules = map[string]rule{
	"tenant_admin":        {"tenant", []string{"organization.read", "organization.manage", "membership.read", "membership.manage", "binding.read", "binding.manage", "segment.version.read"}},
	"agency_operator":     {"advertiser", []string{"order.read", "order.create", "creative.upload", "campaign.publish"}},
	"advertiser_operator": {"advertiser", []string{"order.read", "order.create", "creative.upload", "campaign.publish"}},
	"publisher_operator":  {"publisher", []string{"inventory.read", "inventory.publish"}},
	"finance":             {"organization", []string{"ledger.read", "ledger.export", "payment.request", "payment.approve"}},
	"reviewer":            {"advertiser", []string{"creative.review"}},
	"readonly":            {"organization", []string{"organization.read"}},
}

var (
	ErrHidden          = errors.New("not found")
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrUnavailable     = errors.New("identity unavailable")
)

type Resolver interface {
	Resolve(context.Context) (Principal, error)
}
type Repository interface {
	Lookup(context.Context, Principal, ID) (Organization, error)
}
type Organization struct {
	Tenant, ID ID
	Name, Kind string
	Version    uint64
}
type Reader struct {
	resolver Resolver
	repo     Repository
}

func NewReader(resolver Resolver, repo Repository) Reader { return Reader{resolver, repo} }

// Get accepts only the object identifier. Tenant and actor come from the resolver.
func (r Reader) Get(ctx context.Context, id ID) (Organization, error) {
	p, err := r.resolver.Resolve(ctx)
	if errors.Is(err, ErrUnauthenticated) || err == nil && !p.valid() {
		return Organization{}, ErrUnauthenticated
	}
	if err != nil {
		return Organization{}, ErrUnavailable
	}
	if id == (ID{}) || (!Eligible(p, p.ReadGrant, "tenant", p.Tenant, "organization.read") && !Eligible(p, p.ReadGrant, "organization", id, "organization.read")) {
		return Organization{}, ErrHidden
	}
	row, err := r.repo.Lookup(ctx, p, id)
	if err != nil && !errors.Is(err, ErrHidden) {
		return Organization{}, ErrUnavailable
	}
	if err != nil || row.Tenant != p.Tenant || row.ID != id {
		return Organization{}, ErrHidden
	}
	return row, nil
}
