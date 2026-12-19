package http

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"
)

// Only validated, non-billable notices can finish after a caller disconnect.
// Preserve an earlier deadline and wait synchronously for the store's result.
func noticeContext(parent context.Context) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(time.Second)
	if d, ok := parent.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	return context.WithDeadline(context.WithoutCancel(parent), deadline)
}

type noticeKey struct {
	kind, bid string
	ref       [sha256.Size]byte
}

type noticeCommit struct {
	done      chan struct{}
	committed bool
}

type noticeWrites struct {
	mu     sync.Mutex
	active map[noticeKey]*noticeCommit
}

// Join identical in-flight retries before they can occupy another DB connection
// or lease queue slot. Completed requests still use the durable replay checks.
func (w *noticeWrites) commit(ctx context.Context, kind, bid, ref string, write func() error) error {
	key := noticeKey{kind, bid, sha256.Sum256([]byte(ref))}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.mu.Lock()
		if prior := w.active[key]; prior != nil {
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-prior.done:
				if prior.committed {
					return nil
				}
				// A failed attempt cannot satisfy a retry with time left.
				continue
			}
		}
		if w.active == nil {
			w.active = make(map[noticeKey]*noticeCommit)
		}
		current := &noticeCommit{done: make(chan struct{})}
		w.active[key] = current
		w.mu.Unlock()
		defer func() {
			w.mu.Lock()
			delete(w.active, key)
			close(current.done)
			w.mu.Unlock()
		}()
		err := write()
		current.committed = err == nil
		return err
	}
}
