package limiter

import (
	"context"
	"errors"
	"testing"
)

type fakeRemote struct {
	reply any
	err   error
	calls [][]string
}

func (f *fakeRemote) Do(_ context.Context, args ...string) (any, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	return f.reply, f.err
}

func TestAllowContextUsesSharedBucket(t *testing.T) {
	remote := &fakeRemote{reply: int64(1)}
	l := New()
	l.SetRemote(remote)
	if !l.AllowContext(context.Background(), "supply:test", 2) {
		t.Fatal("expected the remote bucket to allow the first token")
	}
	if len(remote.calls) != 1 || remote.calls[0][0] != "EVAL" || remote.calls[0][3] != "ssp:rate:supply:test" || remote.calls[0][4] != "2" {
		t.Fatalf("unexpected remote call: %#v", remote.calls)
	}
	remote.reply = int64(0)
	if l.AllowContext(context.Background(), "supply:test", 2) {
		t.Fatal("expected the remote bucket to deny an exhausted bucket")
	}
}

func TestAllowContextFallsBackToLocalBucketOnRemoteError(t *testing.T) {
	remote := &fakeRemote{err: errors.New("valkey down")}
	l := New()
	l.SetRemote(remote)
	if !l.AllowContext(context.Background(), "client:test", 1) {
		t.Fatal("local fallback should allow the first call")
	}
	if l.AllowContext(context.Background(), "client:test", 1) {
		t.Fatal("local fallback should enforce the bucket when Valkey is unreachable")
	}
}
