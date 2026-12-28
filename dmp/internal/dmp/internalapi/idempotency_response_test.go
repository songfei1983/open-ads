package internalapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type pendingRecord struct {
	save func(context.Context, IdempotencyRecord) error
}

func (p pendingRecord) Lookup(context.Context, string, string) (IdempotencyRecord, bool, error) {
	return IdempotencyRecord{}, false, nil
}

func (p pendingRecord) Save(ctx context.Context, record IdempotencyRecord) error {
	return p.save(ctx, record)
}

func keyedPost(ctx context.Context) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/internal/v1/snapshots", strings.NewReader("{}"))
	r.Header.Set("Idempotency-Key", "private-key")
	return r
}

type disconnectedWriter struct{ *httptest.ResponseRecorder }

func (disconnectedWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestIdempotencyPersistsBeforeDisconnectedWrite(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := disconnectedWriter{httptest.NewRecorder()}
	var saved context.Context
	h := handler{logger: slog.Default(), idempotency: pendingRecord{save: func(ctx context.Context, record IdempotencyRecord) error {
		saved = ctx
		if ctx.Err() != nil || w.Header().Get("Location") != "" || w.Code != http.StatusOK {
			t.Error("save must be live and precede all response headers")
		}
		if record.Status != http.StatusCreated || record.Body != "created\n" {
			t.Errorf("unexpected recorded result: %d %q", record.Status, record.Body)
		}
		return nil
	}}}
	h.withIdempotency("snapshots:create", func(w http.ResponseWriter, r *http.Request) {
		cancel()
		if !errors.Is(r.Context().Err(), context.Canceled) {
			t.Error("business operation lost request cancellation")
		}
		w.Header().Set("Location", "/job")
		w.WriteHeader(http.StatusCreated)
		if _, err := io.WriteString(w, "created\n"); err != nil {
			t.Error(err)
		}
	})(w, keyedPost(ctx))
	if saved == nil || !errors.Is(saved.Err(), context.Canceled) {
		t.Fatal("missing saved result or save context was not released")
	}
	if w.Code != http.StatusCreated || w.Header().Get("Location") != "/job" {
		t.Fatal("success headers missing after save")
	}
}

func TestIdempotencySaveFailureReplacesSuccess(t *testing.T) {
	var logs strings.Builder
	h := handler{logger: slog.New(slog.NewTextHandler(&logs, nil)), idempotency: pendingRecord{save: func(context.Context, IdempotencyRecord) error {
		return errors.New("private-key contains sensitive input")
	}}}
	w := httptest.NewRecorder()
	h.withIdempotency("identity:revoke", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/revocation")
		writeJSON(w, http.StatusAccepted, "private-result")
	})(w, keyedPost(t.Context()))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "idempotency_unavailable") {
		t.Errorf("save failure: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Location") != "" || strings.Contains(w.Body.String()+logs.String(), "private-") {
		t.Fatal("success headers or sensitive data leaked")
	}
}

func TestIdempotencySaveTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		h := handler{logger: slog.Default(), idempotency: pendingRecord{save: func(ctx context.Context, _ IdempotencyRecord) error {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("unbounded save")
			}
			<-ctx.Done()
			return ctx.Err()
		}}}
		w := httptest.NewRecorder()
		h.withIdempotency("snapshots:create", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
		})(w, keyedPost(t.Context()))
		if elapsed := time.Since(start); elapsed != 2*time.Second || w.Code != http.StatusServiceUnavailable {
			t.Fatalf("blocked save completed after %s with status %d", elapsed, w.Code)
		}
	})
}

func TestIdempotencySkipsFailedOperation(t *testing.T) {
	h := handler{logger: slog.Default(), idempotency: pendingRecord{save: func(context.Context, IdempotencyRecord) error {
		t.Fatal("business failure must not be saved")
		return nil
	}}}
	w := httptest.NewRecorder()
	h.withIdempotency("snapshots:create", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, "req", http.StatusBadRequest, "invalid_request", "invalid job")
	})(w, keyedPost(t.Context()))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_request") {
		t.Fatalf("business failure changed: %d %s", w.Code, w.Body.String())
	}
}
