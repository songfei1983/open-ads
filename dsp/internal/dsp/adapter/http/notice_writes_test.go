package http

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestNoticeWriteFailureDoesNotSatisfyRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w noticeWrites
		fail := errors.New("storage failed")
		unblock := make(chan struct{})
		first := make(chan error, 1)
		go func() { first <- w.commit(t.Context(), "win", "a", "ref", func() error { <-unblock; return fail }) }()
		synctest.Wait()
		for _, key := range [][3]string{{"loss", "a", "ref"}, {"win", "b", "ref"}, {"win", "a", "different"}} {
			if err := w.commit(t.Context(), key[0], key[1], key[2], func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		if err := w.commit(ctx, "win", "a", "ref", func() error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait deadline: %v", err)
		}
		again := make(chan error, 1)
		retried := false
		go func() { again <- w.commit(t.Context(), "win", "a", "ref", func() error { retried = true; return nil }) }()
		synctest.Wait()
		close(unblock)
		if !errors.Is(<-first, fail) || <-again != nil || !retried || len(w.active) != 0 {
			t.Error("retry skipped, lost failure or leaked pending commit")
		}
	})
}
