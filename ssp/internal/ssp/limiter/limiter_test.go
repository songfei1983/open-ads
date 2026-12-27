package limiter

import (
	"strconv"
	"testing"
	"time"
)

func TestConcurrentBurstAndRefill(t *testing.T) {
	l := New()
	start := time.Unix(100, 0)
	now := start
	l.now = func() time.Time { return now }
	results := make(chan bool, 64)
	for range cap(results) {
		go func() { results <- l.AllowContext(t.Context(), "client", 4) }()
	}
	allowed := 0
	for range cap(results) {
		if <-results {
			allowed++
		}
	}
	if allowed != 4 {
		t.Fatalf("burst allowed %d, want 4", allowed)
	}
	for _, tc := range []struct {
		ms   int
		want bool
	}{
		{-500, false}, {0, false}, {125, false}, {250, true}, {250, false},
		{5000, true}, {5000, true}, {5000, true}, {5000, true}, {5000, false},
	} {
		now = start.Add(time.Duration(tc.ms) * time.Millisecond)
		if got := l.Allow("client", 4); got != tc.want {
			t.Fatalf("at %dms allowed=%t", tc.ms, got)
		}
	}
}

func TestIdleBucketPruning(t *testing.T) {
	l := New()
	now := time.Unix(100, 0)
	l.now = func() time.Time { return now }
	l.Allow("old", 1)
	now = now.Add(time.Second)
	l.Allow("boundary", 1)
	now = now.Add(10 * time.Minute)
	for i := range 4094 {
		l.Allow(strconv.Itoa(i), 1)
	}
	if l.buckets["old"] != nil || l.buckets["boundary"] == nil || len(l.buckets) != 4095 {
		t.Fatal("expected only buckets idle longer than ten minutes to be removed")
	}
}

func TestLocalFallbackContinuity(t *testing.T) {
	l := New()
	l.now = func() time.Time { return time.Unix(100, 0) }
	remote := &fakeRemote{reply: "1"}
	l.SetRemote(remote)
	if !l.AllowContext(t.Context(), "a", 0) || len(remote.calls) != 0 {
		t.Fatal("disabled limit consulted remote")
	}
	if !l.AllowContext(t.Context(), "a", 1) || l.AllowContext(t.Context(), "a", 1) {
		t.Fatal("unexpected reply must use local budget")
	}
	l.SetRemote(nil)
	if l.AllowContext(t.Context(), "a", 1) || !l.AllowContext(t.Context(), "b", 1) || len(remote.calls) != 2 {
		t.Fatal("detaching remote must preserve per-key local budgets")
	}
}
