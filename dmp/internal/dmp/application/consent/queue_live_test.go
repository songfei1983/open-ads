//go:build consentlive && reportlive

package consent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestEraseQueue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a, b, s := metricFixture(t, "queue")
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	k := TaskKey{s.Tenant, s.SubjectRef, metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding), 8, EraseMetrics}
	hits := make(chan bool, 8)
	exchange := func(_ context.Context, target, claim string, post bool) ([]byte, error) {
		hits <- post
		if target != eraseID(k) || post {
			return nil, ErrPending
		}
		return ed25519.Sign(key, deletionProof(target, claim)), nil
	}
	q := eraseQueue{a, k.SubjectRef, k.Scope, pub, exchange, false}
	must(t, q.step(ctx))
	must(t, b.BeginDeny(ctx, s.SubjectRef))
	wrong := q
	wrong.scope = strings.Repeat("0", 64)
	must(t, wrong.step(ctx))
	if len(hits) != 0 {
		t.Fatal("unbound consumption")
	}
	run, stop := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() { result <- q.run(run, time.Hour) }()
	select {
	case post := <-hits:
		if !post {
			t.Error("missing initial post")
		}
	case <-ctx.Done():
		t.Fatal("no queue progress")
	}
	stop()
	if !errors.Is(<-result, context.Canceled) {
		t.Fatal("worker did not stop")
	}
	if q.step(run) == nil {
		t.Fatal("canceled read succeeded")
	}
	checkTask(t, b, s, "pending")
	q.a = b
	must(t, q.step(ctx))
	if len(hits) != 1 || <-hits {
		t.Fatal("expected only receipt lookup")
	}
	checkTask(t, b, s, "confirmed")
	must(t, q.step(ctx))
	if len(hits) != 0 || q.run(ctx, 0) == nil {
		t.Fatal("terminal replay or unbounded loop")
	}
}
