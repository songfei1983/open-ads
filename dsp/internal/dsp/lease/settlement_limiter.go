package lease

import (
	"context"
	"sync"
)

// Allow one transaction to prepare while another holds the lease row.
// Only the first lease is used so multi-scope requests never nest permits.
const concurrentSettlementsPerLease = 2

type settlementLimiter struct {
	mu     sync.Mutex
	active map[string]*leaseQueue
}

type leaseQueue struct {
	slots chan struct{}
	refs  int // holders and waiters
}

func (l *settlementLimiter) acquire(ctx context.Context, id string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.active == nil {
		l.active = make(map[string]*leaseQueue)
	}
	q := l.active[id]
	if q == nil {
		q = &leaseQueue{slots: make(chan struct{}, concurrentSettlementsPerLease)}
		l.active[id] = q
	}
	q.refs++
	l.mu.Unlock()

	drop := func() {
		l.mu.Lock()
		q.refs--
		if q.refs == 0 {
			delete(l.active, id)
		}
		l.mu.Unlock()
	}
	select {
	case q.slots <- struct{}{}:
		return func() { <-q.slots; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
