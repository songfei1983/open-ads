package frequency

import "time"

// Internal reducer only. No wire decoder, authority or grant. A future
// adapter must authenticate facts and lock the durable aggregate first.
type phase uint8

const (
	held phase = iota + 1
	expiredPending
	released
	committed
)

type kind uint8

const (
	accepted kind = iota + 1
	noAcceptance
)

// At is SSP first acceptance, or the exclusive complete-through watermark.
// Proof is the immutable event or absence-proof ID, never a timeout.
type receipt struct {
	Bid
	Generation uint64
	Proof      ID
	Kind       kind
	At         time.Time
}

type state struct {
	plan    Plan
	phase   phase
	last    receipt
	anomaly bool
}

func (p Plan) initial() state  { return state{plan: p, phase: held} }
func (s state) occupied() bool { return s.phase == held || s.phase == expiredPending }
func (s state) expire(now time.Time) state {
	if s.phase == held && !now.Before(s.plan.pending) {
		s.phase = expiredPending
	}
	return s
}

type increment struct {
	Hold
	anomaly bool
}

// apply returns the complete replacement state and only the committed
// increments. Leaving occupied removes every original window hold atomically
// with these increments. Durable proof history remains append-only.
func (s state) apply(f receipt) (state, []increment, error) {
	if len(s.plan.holds) == 0 || f.Proof == (ID{}) || f.At.IsZero() {
		return s, nil, ErrPlan
	}
	first := s.plan.holds[0]
	if f.Bid != first.ID.Bid || f.Generation != first.Generation {
		return s, nil, ErrPlan
	}
	f.At = f.At.UTC()
	if f == s.last {
		return s, nil, nil
	}
	if s.phase == committed || f.Proof == s.last.Proof {
		return s, nil, ErrPlan
	}
	switch f.Kind {
	case noAcceptance:
		if !s.occupied() || f.At.Before(s.plan.until) {
			return s, nil, ErrPlan
		}
		s.phase = released
		s.last = f
		return s, nil, nil
	case accepted:
		return s.accept(f)
	default:
		return s, nil, ErrPlan
	}
}

func (s state) accept(f receipt) (state, []increment, error) {
	actual, err := s.plan.Actual(f.At)
	if err != nil {
		return s, nil, err
	}
	s.anomaly = s.phase == released
	s.phase = committed
	s.last = f
	delta := make([]increment, len(actual))
	for i, h := range actual {
		delta[i] = increment{h, s.anomaly}
	}
	return s, delta, nil
}

type tally struct {
	Committed, Overage uint64
	Frozen             bool
}

// Derived against the original cap. Never clear existing freezes on storage.
func (d increment) count(before uint32) tally {
	after := uint64(before) + 1
	excess := after - min(after, uint64(d.Cap))
	return tally{after, excess, d.anomaly || excess > 0}
}

// usage is a complete locked snapshot, including any subject/scope freeze
// inherited from other windows. Missing entries never mean unused capacity.
type usage struct {
	Committed, Active, Uncertain uint64
	Generation, Version          uint64
	CurrentCap                   uint32
	Frozen                       bool
}

// fits only checks arithmetic. It neither admits a bid nor grants consent.
func (p Plan) fits(counts map[Key]usage) bool {
	for _, h := range p.holds {
		u, ok := counts[h.Key]
		if !ok || u.Generation != h.Generation || u.Version != h.PolicyVersion || u.CurrentCap != h.Cap || u.Frozen || u.Uncertain != 0 {
			return false
		}
		capCount := uint64(u.CurrentCap)
		if u.Committed >= capCount || u.Active >= capCount-u.Committed {
			return false
		}
	}
	return len(p.holds) > 0
}
