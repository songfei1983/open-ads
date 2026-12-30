//go:build qualitylive

package quality

import (
	"sync"
	"time"
)

// TrialCounts counts observations after upstream deduplication. GIVT and
// SIVT are rule hits, Suspected counts their union once per observation.
type TrialCounts struct {
	Seen, GIVT, SIVT, Suspected, WouldBlock, Review, Unknown uint64
}

// Trial pins two local, observation-only evaluators. The control plane may
// retire the candidate once. There is no serving, grant or settlement port.
type Trial struct {
	mu         sync.Mutex
	scope      Scope
	rules      [2]Shadow
	counts     [2]TrialCounts
	start, end time.Time
	retired    bool
}

func NewTrial(scope Scope, base, candidate Shadow, start, end time.Time) *Trial {
	if !scope.valid() || base.Version == 0 || candidate.Version <= base.Version || start.IsZero() || !end.After(start) {
		return nil
	}
	return &Trial{scope: scope, rules: [2]Shadow{base, candidate}, start: start, end: end}
}

func (r *Trial) Withdraw(scope Scope, version uint64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if scope != r.scope || version != r.rules[1].Version || r.retired {
		return false
	}
	r.retired = true
	return true
}

// Observe serializes local cache reads with withdrawal. Never use a remote
// SupplyCache here. Expiry is terminal even if the test clock winds back.
func (r *Trial) Observe(e Event, at time.Time) Decision {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e.Scope != r.scope || !r.scope.valid() {
		return Decision{Outcome: Unknown, Reason: "scope"}
	}
	if !at.Before(r.end) {
		r.retired = true
	}
	i := 0
	if !r.retired && !at.Before(r.start) {
		i = 1
	}
	d := r.rules[i].Evaluate(e, at)
	if !d.Duplicate {
		r.counts[i].add(d)
	}
	return d
}

func (c *TrialCounts) add(d Decision) {
	c.Seen++
	c.GIVT += uint64(len(d.GIVT))
	c.SIVT += uint64(len(d.SIVT))
	if len(d.GIVT)+len(d.SIVT) > 0 {
		c.Suspected++
	}
	switch d.Outcome {
	case Block:
		c.WouldBlock++
	case Review:
		c.Review++
	case Unknown:
		c.Unknown++
	}
}

func (r *Trial) Counts() (TrialCounts, TrialCounts) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts[0], r.counts[1]
}
