package noticeoutbox

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

type unavailableWrites struct{ fakeQueue }

func (*unavailableWrites) MarkDelivered(context.Context, Item, int, time.Time) error {
	return context.DeadlineExceeded
}
func (*unavailableWrites) MarkRetry(context.Context, Item, int, string, time.Time) error {
	return context.DeadlineExceeded
}
func (*unavailableWrites) MarkFailed(context.Context, Item, int, string) error {
	return context.DeadlineExceeded
}

func TestNoticeWriteFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/busy" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	q := new(unavailableWrites)
	var log bytes.Buffer
	s := Sender{Store: q, Client: server.Client(), Logger: slog.New(slog.NewTextHandler(&log, nil)), Metrics: new(observability.Metrics)}
	q.setDue(Item{NoticeID: "ok", URLTemplate: server.URL}, Item{NoticeID: "later", URLTemplate: server.URL + "/busy", ReplaySafe: true}, Item{NoticeID: "spent", AttemptCount: 8, URLTemplate: server.URL})
	if n, err := s.Drain(t.Context()); err != nil || n != 1 {
		t.Fatalf("HTTP successes: %d %v", n, err)
	}
	for _, want := range []string{"failed to mark notice delivered", "failed to reschedule notice", "failed to mark notice failed"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("missing %q in %s", want, log.String())
		}
	}
}

func TestNoticeShutdownDuringDelivery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { cancel(); w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	q := new(fakeQueue)
	q.setDue(Item{URLTemplate: server.URL, ReplaySafe: true})
	s := Sender{Store: q, Client: server.Client(), Timeout: 5 * time.Second}
	if n, err := s.Drain(ctx); err != nil || n != 0 {
		t.Fatalf("interrupted: %d %v", n, err)
	}
	if a, b, c := q.counts(); a+b+c != 0 {
		t.Fatalf("shutdown wrote %d/%d/%d", a, b, c)
	}
	if _, err := s.Drain(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("next drain: %v", err)
	}
}

func TestNoticeInvalidConfiguration(t *testing.T) {
	ctx := t.Context()
	var s Sender
	if _, err := s.Drain(ctx); err == nil {
		t.Fatal("missing queue accepted")
	}
	if _, err := s.send(ctx, Item{}); err == nil {
		t.Fatal("missing client accepted")
	}
	s.Client = &http.Client{}
	if _, err := s.send(ctx, Item{URLTemplate: "%xx"}); err == nil {
		t.Fatal("invalid URL accepted")
	}
	if _, err := NewStore(nil, "bad"); err == nil {
		t.Fatal("invalid tenant accepted")
	}
	store, err := NewStore(nil, "018f7a3b2c9d7e1fa3b4c5d6e7f89010")
	if err != nil {
		t.Fatal(err)
	}
	key := store.Tenant()
	key[0] = 0
	if store.Tenant()[0] != 1 {
		t.Fatal("mutable tenant")
	}
	if n, err := store.Enqueue(ctx, nil, time.Now()); n != 0 || err != nil {
		t.Fatalf("empty: %d %v", n, err)
	}
}
