package quality

import (
	"context"
	"sync"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

type Stage uint8

const (
	Pending Stage = iota + 1
	Decided
	Appealed
	Closed
)

// TicketSubject comes from a trusted finding and property ownership mapping.
type TicketSubject struct {
	Scope                                     Scope
	Publisher, Advertiser, TicketID, Evidence Ref
	RuleVersion, PolicyVersion                uint64
}

// Transition deliberately has no actor, tenant or role fields.
type Transition struct {
	Version       uint64
	To            Stage
	Result        Outcome
	Key, Evidence Ref
}

type ticketEntry struct {
	Command           Transition
	Actor, Membership rbac.ID
	Epoch             uint64
	At                time.Time
}

// TicketAuthority must check a dedicated quality action and live scope on
// every call, including retries. Return the granted action key, or an empty string on denial.
type TicketAuthority func(context.Context, TicketSubject, Stage) (rbac.Principal, string)

type ticket struct {
	mu        sync.Mutex
	subject   TicketSubject
	authorize TicketAuthority
	version   uint64
	history   [3]ticketEntry
}

// NewTicket models one synthetic aggregate only. A persistent adapter must
// fence authorization, compare version and append audit in one transaction.
func NewTicket(s TicketSubject, auth TicketAuthority) *ticket {
	if !s.Scope.valid() || s.Publisher == (Ref{}) || s.Advertiser == (Ref{}) || s.Publisher == s.Advertiser || s.TicketID == (Ref{}) || s.Evidence == (Ref{}) || s.RuleVersion == 0 || s.PolicyVersion == 0 || auth == nil {
		return nil
	}
	return &ticket{subject: s, authorize: auth, version: 1}
}

func (s TicketSubject) eligible(p rbac.Principal, to Stage, granted string) bool {
	switch to {
	case Appealed:
		if granted != "quality.ticket.appeal" {
			return false
		}
	case Decided:
		if granted != "quality.ticket.decide" {
			return false
		}
	case Closed:
		if granted != "quality.ticket.close" {
			return false
		}
	default:
		return false
	}
	if p.Service || p.Tenant != rbac.ID(s.Scope.Tenant) {
		return false
	}
	if to == Appealed {
		return rbac.Eligible(p, p.ReadGrant, "publisher", rbac.ID(s.Publisher), "inventory.read")
	}
	return p.Kind == "advertiser" && p.Organization == rbac.ID(s.Advertiser) && rbac.Eligible(p, p.ReadGrant, "advertiser", rbac.ID(s.Advertiser), "creative.review")
}

func (c Transition) valid() bool {
	if c.Key == (Ref{}) || c.Evidence == (Ref{}) {
		return false
	}
	switch c.To {
	case Decided, Closed:
		return c.Result == Allow || c.Result == Block
	case Appealed:
		return c.Result == Review
	default:
		return false
	}
}

// Apply returns only the original receipt version. Even an Allow disposition
// has no effect on authorization, delivery, or the financial ledger.
func (t *ticket) Apply(ctx context.Context, c Transition, at time.Time) (uint64, error) {
	if t == nil || !c.valid() || at.IsZero() {
		return 0, rbac.ErrHidden
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p, granted := t.authorize(ctx, t.subject, c.To)
	if ctx.Err() != nil || !t.subject.eligible(p, c.To, granted) {
		return 0, rbac.ErrHidden
	}
	return t.append(c, p, at.UTC())
}

func (t *ticket) append(c Transition, p rbac.Principal, at time.Time) (uint64, error) {
	for _, e := range t.history[:t.version-1] {
		if e.Command.Key == c.Key {
			if e.Command == c && e.Actor == p.Actor && e.Membership == p.Membership && e.Epoch == p.Epoch {
				return c.Version + 1, nil
			}
			return 0, rbac.ErrHidden
		}
		if e.Actor == p.Actor || at.Before(e.At) {
			return 0, rbac.ErrHidden
		}
	}
	if c.Version != t.version || uint64(c.To) != t.version+1 {
		return 0, rbac.ErrHidden
	}
	t.history[t.version-1] = ticketEntry{c, p.Actor, p.Membership, p.Epoch, at}
	t.version++
	return t.version, nil
}
