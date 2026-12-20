package observability

import (
	"crypto/sha256"
	"fmt"
	"io"
	"sync"
	"time"
)

const maxViews = 16384
const viewTTL = 30 * time.Second

type observation struct {
	key   [32]byte
	until time.Time
}

// Views only tracks opted-in, newly booked SDK impressions on this instance.
// No token, audience, IP or placement is retained.
type Views struct {
	mu                                           sync.Mutex
	pending                                      map[[32]byte]bool
	queue                                        []observation
	visible, below, missing, overflow, unmatched uint64
}

func (v *Views) expire(now time.Time) {
	for len(v.queue) > 0 && !now.Before(v.queue[0].until) {
		key := v.queue[0].key
		if v.pending[key] {
			v.missing++
			delete(v.pending, key)
		}
		v.queue = v.queue[1:]
	}
}

func (v *Views) Begin(raw string) {
	key := sha256.Sum256([]byte(raw))
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now()
	v.expire(now)
	if len(v.queue) >= maxViews {
		v.overflow++
		return
	}
	if v.pending == nil {
		v.pending = make(map[[32]byte]bool)
	}
	v.pending[key] = true
	v.queue = append(v.queue, observation{key, now.Add(viewTTL)})
}

func (v *Views) Finish(raw string, visible bool) bool {
	key := sha256.Sum256([]byte(raw))
	v.mu.Lock()
	defer v.mu.Unlock()
	v.expire(time.Now())
	if !v.pending[key] {
		v.unmatched++
		return false
	}
	delete(v.pending, key)
	if visible {
		v.visible++
	} else {
		v.below++
	}
	return true
}

func (v *Views) write(w io.Writer) {
	v.mu.Lock()
	v.expire(time.Now())
	counts := [5]uint64{v.visible, v.below, v.missing, v.overflow, v.unmatched}
	pending := len(v.pending)
	v.mu.Unlock()
	for i, label := range []string{"viewable", "below_threshold", "missing", "overflow", "unmatched"} {
		fmt.Fprintf(w, "open_ads_ssp_viewability_total{outcome=%q} %d\n", label, counts[i])
	}
	fmt.Fprintf(w, "open_ads_ssp_viewability_pending %d\n", pending)
}
