package gate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type commandStep struct {
	args  []string
	reply any
	err   error
}

type steps struct {
	t       *testing.T
	pending []commandStep
}

func (s *steps) Do(_ context.Context, args ...string) (any, error) {
	s.t.Helper()
	if len(s.pending) == 0 || !slices.Equal(args, s.pending[0].args) {
		s.t.Fatalf("unexpected command %q", args)
	}
	step := s.pending[0]
	s.pending = s.pending[1:]
	return step.reply, step.err
}

func scripted(t *testing.T, commands ...commandStep) *Gate {
	t.Helper()
	s := &steps{t, commands}
	t.Cleanup(func() {
		if len(s.pending) != 0 {
			t.Errorf("%d commands missing", len(s.pending))
		}
	})
	return &Gate{client: s, tenant: "one", now: func() time.Time { return time.UnixMilli(1234) }}
}

const (
	epochKey  = "dmp:one:gate:epoch"
	denyKey   = "dmp:one:gate:deny:ns:token"
	flightKey = "dmp:one:gate:inflight:ns:token"
)

func readEpochStep(value any) commandStep {
	return commandStep{args: []string{"GET", epochKey}, reply: value}
}

func TestRecoverPublicationOrder(t *testing.T) {
	ctx := t.Context()
	entries := make([]DenyEntry, 501)
	batch := []string{"EVAL", buildScript, "500"}
	for i := range entries {
		entries[i] = DenyEntry{Namespace: "ns", Token: fmt.Sprint(i)}
		if i < 500 {
			batch = append(batch, fmt.Sprintf("dmp:one:gate:deny:ns:%d", i))
		}
	}
	entries[0].ReasonCode = "withdrawn"
	batch = append(batch, "withdrawn")
	last := []string{"EVAL", buildScript, "1", "dmp:one:gate:deny:ns:500", "rebuild"}
	offline := errors.New("offline")
	publish := []string{"SET", epochKey, "1", "NX"}
	g := scripted(t, readEpochStep(nil), readEpochStep(nil), commandStep{batch, int64(500), nil}, commandStep{last, nil, offline},
		readEpochStep(nil), readEpochStep(nil), commandStep{batch, int64(500), nil}, commandStep{last, int64(1), nil},
		commandStep{publish, nil, nil}, readEpochStep("7"))
	loads := 0
	load := func(context.Context) ([]DenyEntry, error) { loads++; return entries, nil }
	if n, err := g.Recover(ctx, load); n != 0 || !errors.Is(err, ErrUnavailable) || errors.Is(err, offline) {
		t.Fatalf("partial rebuild: %d %v", n, err)
	}
	for range 2 {
		if n, err := g.Recover(ctx, load); n != 7 || err != nil {
			t.Fatalf("concurrent publisher: %d %v", n, err)
		}
	}
	if loads != 2 {
		t.Fatalf("loaded %d times", loads)
	}
	if n, err := g.EnsureEpoch(ctx, nil); err != nil || n != 7 {
		t.Fatal(n, err)
	}
}

func TestRecoveryFailsClosed(t *testing.T) {
	offline := errors.New("offline")
	for _, tc := range []struct {
		name     string
		commands []commandStep
		loadErr  error
		loads    int
	}{
		{"invalid epoch", []commandStep{readEpochStep("bad")}, nil, 0},
		{"read", []commandStep{{[]string{"GET", epochKey}, nil, offline}}, nil, 0},
		{"load", []commandStep{readEpochStep(nil)}, offline, 1},
		{"recheck", []commandStep{readEpochStep(nil), readEpochStep("bad")}, nil, 1},
		{"publish", []commandStep{readEpochStep(nil), readEpochStep(nil), {[]string{"SET", epochKey, "1", "NX"}, nil, offline}}, nil, 1},
		{"read back", []commandStep{readEpochStep(nil), readEpochStep(nil), {[]string{"SET", epochKey, "1", "NX"}, "OK", nil}, readEpochStep("bad")}, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := scripted(t, tc.commands...)
			loads := 0
			n, err := g.Recover(t.Context(), func(context.Context) ([]DenyEntry, error) { loads++; return nil, tc.loadErr })
			if n != 0 || !errors.Is(err, ErrUnavailable) || loads != tc.loads {
				t.Fatalf("epoch=%d err=%v loads=%d", n, err, loads)
			}
		})
	}
}

func TestEpochAndLeaseChecks(t *testing.T) {
	ctx := t.Context()
	admit := []string{"EVAL", admitScript, "3", epochKey, flightKey, denyKey, "7", "lease", "1234"}
	finish := []string{"EVAL", finalizeScript, "3", epochKey, flightKey, denyKey, "lease", "7"}
	offline := errors.New("offline")
	for _, tc := range []struct {
		reply                        any
		err, admission, finalization error
	}{
		{[]any{int64(1)}, nil, nil, nil},
		{[]any{int64(0)}, nil, ErrSubjectDenied, ErrSubjectDenied},
		{[]any{int64(-1)}, nil, ErrNotReady, ErrEpochMismatch},
		{nil, offline, ErrUnavailable, ErrUnavailable},
		{[]any{}, nil, ErrSubjectDenied, ErrSubjectDenied},
		{[]any{"bad"}, nil, ErrSubjectDenied, ErrSubjectDenied},
	} {
		g := scripted(t, readEpochStep("7"), commandStep{admit, tc.reply, tc.err}, commandStep{finish, tc.reply, tc.err})
		if err := g.Admit(ctx, "ns", "token", "lease"); !errors.Is(err, tc.admission) {
			t.Fatalf("admit %v: %v", tc.reply, err)
		}
		if err := g.Finalize(ctx, "ns", "token", "lease"); !errors.Is(err, tc.finalization) {
			t.Fatalf("finalize %v: %v", tc.reply, err)
		}
	}
	g := scripted(t, readEpochStep("7"), commandStep{admit, []any{int64(-2), "8"}, nil}, readEpochStep("8"))
	if err := g.Admit(ctx, "ns", "token", "lease"); !errors.Is(err, ErrEpochMismatch) || !strings.Contains(err.Error(), "8") {
		t.Fatal(err)
	}
	if n, err := g.Epoch(ctx); n != 8 || err != nil {
		t.Fatal(n, err)
	}
	g = scripted(t, readEpochStep(nil), readEpochStep(nil), readEpochStep(nil))
	for _, err := range []error{g.Ready(ctx), g.Admit(ctx, "ns", "token", "lease"), g.Finalize(ctx, "ns", "token", "lease")} {
		if !errors.Is(err, ErrNotReady) {
			t.Fatal(err)
		}
	}
}

func TestRevocationCounts(t *testing.T) {
	for _, tc := range []struct {
		reply any
		err   error
		want  uint64
	}{
		{int64(2), nil, 2}, {int64(-1), nil, 0}, {"0", nil, 0}, {nil, context.DeadlineExceeded, 0},
	} {
		g := scripted(t, commandStep{[]string{"EVAL", denyScript, "2", denyKey, flightKey, "withdrawn", "1234"}, tc.reply, tc.err},
			commandStep{[]string{"EVAL", drainScript, "1", flightKey, "1234"}, tc.reply, tc.err})
		check := func(n uint64, err error) {
			t.Helper()
			if n != tc.want || (tc.want == 0 && !errors.Is(err, ErrUnavailable)) || (tc.want > 0 && err != nil) {
				t.Fatalf("reply=%v count=%d err=%v", tc.reply, n, err)
			}
		}
		check(g.Deny(t.Context(), "ns", "token", "withdrawn"))
		check(g.InFlight(t.Context(), "ns", "token"))
	}
}

func TestReasonBounds(t *testing.T) {
	for raw, want := range map[string]string{" ": "user_request", " erase ": "erase", strings.Repeat("x", 33): strings.Repeat("x", 32)} {
		if got := NormalizeReason(raw); got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
}
