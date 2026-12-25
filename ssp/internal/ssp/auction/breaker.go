package auction

import (
	"sync"
	"time"
)

// dspCircuitBreaker is the small per-endpoint circuit used by the bidder
// caller. It is intentionally in-process: a restart (or another replica)
// starts closed and recovers naturally. Configuration toggles it off for
// tests; production leaves it enabled.
type dspCircuitBreaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	states    map[string]*dspCircuitState
}

type dspCircuitState struct {
	failures  int
	openUntil time.Time
}

func newDSPCircuitBreaker(threshold int, cooldown time.Duration) *dspCircuitBreaker {
	return &dspCircuitBreaker{threshold: threshold, cooldown: cooldown, states: make(map[string]*dspCircuitState)}
}

// allow reports whether the endpoint is callable at now. After the cooldown
// a probe is allowed; a failed probe reopens immediately because the failure
// counter is retained until a successful call resets it.
func (b *dspCircuitBreaker) allow(key string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	state := b.states[key]
	return state == nil || !now.Before(state.openUntil)
}

func (b *dspCircuitBreaker) record(key, outcome string, now time.Time) {
	if outcome != "ok" && outcome != "timeout" && outcome != "error" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	state := b.states[key]
	if state == nil {
		state = &dspCircuitState{}
		b.states[key] = state
	}
	if outcome == "ok" {
		state.failures = 0
		state.openUntil = time.Time{}
		return
	}
	state.failures++
	if state.failures >= b.threshold {
		state.openUntil = now.Add(b.cooldown)
	}
}
