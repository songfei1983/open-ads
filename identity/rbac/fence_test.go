package rbac

import (
	"context"
	"errors"
	"testing"
)

type fakeAuthority struct {
	epoch, released        uint64
	unavailable, loseReply bool
}

func (a *fakeAuthority) state(context.Context, ID) (uint64, uint64, error) {
	if a.unavailable {
		return 0, 0, ErrUnavailable
	}
	return a.epoch, a.released, nil
}
func (a *fakeAuthority) release(_ context.Context, _ ID, e uint64) error {
	if e != a.epoch {
		return ErrUnavailable
	}
	a.released = e
	if a.loseReply {
		return ErrUnavailable
	}
	return nil
}

type fakeTarget struct {
	epoch      uint64
	fail, lose bool
}

func (s *fakeTarget) advance(ctx context.Context, _ ID, _ string, e uint64) error {
	if ctx.Err() != nil || s.fail || s.epoch > e {
		return ErrUnavailable
	}
	s.epoch = e
	if s.lose {
		return ErrUnavailable
	}
	return nil
}

func TestFenceRecovery(t *testing.T) {
	a := &fakeAuthority{epoch: 2, released: 1}
	left, right := &fakeTarget{epoch: 1}, &fakeTarget{epoch: 1, fail: true}
	f := cohort{a, left, right}
	id := ID{1}
	if f.recover(t.Context(), id) == nil || left.epoch != 2 || a.released != 1 {
		t.Fatal("partial release")
	}
	right.fail = false
	right.lose = true
	if f.recover(t.Context(), id) == nil || a.released != 1 {
		t.Fatal("unknown target commit")
	}
	right.lose = false
	a.loseReply = true
	if f.recover(t.Context(), id) == nil || a.released != 2 {
		t.Fatal("unknown authority commit")
	}
	a.loseReply = false
	if err := f.recover(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	a.unavailable = true
	if !errors.Is(f.recover(t.Context(), id), ErrUnavailable) {
		t.Fatal("authority outage")
	}
	a.unavailable = false
	left.epoch = 3
	if f.recover(t.Context(), id) == nil || left.epoch != 3 {
		t.Fatal("rollback")
	}
}
