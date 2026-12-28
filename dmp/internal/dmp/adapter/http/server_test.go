package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adapterHTTP "github.com/songfei1983/open-ads/dmp/internal/dmp/adapter/http"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/config"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

func closeTestResource(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func testRequest(t *testing.T, method, url string, body io.Reader) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return http.DefaultClient.Do(req)
}

func newTestServer() *adapterHTTP.Server {
	cfg := &config.Config{
		ServiceName: "test-dmp",
		Port:        8082,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := adapterHTTP.NewServer(cfg, logger)
	srv.SetReady(true)
	return srv
}

func TestHealthz(t *testing.T) {
	srv := newTestServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := testRequest(t, http.MethodGet, ts.URL+"/healthz", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer closeTestResource(t, resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200 OK, got %d", resp.StatusCode)
	}

	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("expected status ok, got %v", body["status"])
	}
}

func TestReadyz(t *testing.T) {
	srv := newTestServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := testRequest(t, http.MethodGet, ts.URL+"/readyz", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer closeTestResource(t, resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected 200, got %d", resp.StatusCode)
	}

	srv.SetReady(false)
	respNotReady, err := testRequest(t, http.MethodGet, ts.URL+"/readyz", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer closeTestResource(t, respNotReady.Body)

	if respNotReady.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", respNotReady.StatusCode)
	}
}

func TestInternalAPIIsDelegatedToTheInternalHandler(t *testing.T) {
	srv := newTestServer()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Without a configured internal token or snapshot store the internal API
	// answers 503 instead of pretending to resolve audiences.
	resp, err := testRequest(t, http.MethodPost, ts.URL+"/internal/v1/audiences:resolve",
		strings.NewReader(`{"namespace":"publisher-account-v1","subject_token":"`+strings.Repeat("ab", 32)+`"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer closeTestResource(t, resp.Body)

	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured internal API should be 503, got %d", resp.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["code"] != "internal_api_unconfigured" {
		t.Fatalf("unexpected error code: %v", body)
	}
}

// slowSnapshotService proves internal API routes are not bound by the bid-path
// deadline, which is a few milliseconds and would cancel any ClickHouse read.
type slowSnapshotService struct {
	delay time.Duration
}

func (s slowSnapshotService) CreateJob(context.Context, snapshot.CreateJobInput) (snapshot.Job, error) {
	return snapshot.Job{}, errors.New("not used")
}

func (s slowSnapshotService) GetJob(context.Context, string) (snapshot.Job, error) {
	return snapshot.Job{}, errors.New("not used")
}

func (s slowSnapshotService) AppendRows(context.Context, string, []snapshot.MemberRow) (snapshot.AppendResult, error) {
	return snapshot.AppendResult{}, errors.New("not used")
}

func (s slowSnapshotService) Verify(context.Context, string) (snapshot.Job, error) {
	return snapshot.Job{}, errors.New("not used")
}

func (s slowSnapshotService) Publish(context.Context, string) (snapshot.Job, error) {
	return snapshot.Job{}, errors.New("not used")
}

func (s slowSnapshotService) DeleteSnapshot(context.Context, string) (uint64, error) {
	return 0, errors.New("not used")
}

func (s slowSnapshotService) ListCurrentPublications(context.Context) ([]snapshot.Publication, error) {
	return nil, errors.New("not used")
}

func (s slowSnapshotService) Resolve(ctx context.Context, _ snapshot.ResolveInput) (snapshot.ResolveResult, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return snapshot.ResolveResult{}, ctx.Err()
	}
	return snapshot.ResolveResult{}, snapshot.ErrNoPublication
}

func (s slowSnapshotService) ListJobs(ctx context.Context) ([]snapshot.Job, error) {
	select {
	case <-time.After(s.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return []snapshot.Job{}, nil
}

func TestInternalAPIHasItsOwnBudget(t *testing.T) {
	cfg := &config.Config{
		ServiceName:    "test-dmp",
		Port:           8082,
		RequestTimeout: time.Millisecond,
		InternalToken:  "dmp-internal-token-0123456789abcdef",
		AdminTenantID:  "00000000-0000-0000-0000-000000000001",
		AdminActor:     "sandbox-operator",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := adapterHTTP.NewServer(cfg, logger, adapterHTTP.WithSnapshotService(slowSnapshotService{delay: 30 * time.Millisecond}))
	srv.SetReady(true)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/internal/v1/snapshots", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+cfg.InternalToken)
	response, err := ts.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("internal API request should outlive the bid-path deadline, got %d", response.StatusCode)
	}

	// Audience resolution also reads ClickHouse, so it must not inherit the
	// bid-path deadline either.
	resolveRequest, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/internal/v1/audiences:resolve",
		strings.NewReader(`{"tenant_id":"00000000-0000-0000-0000-000000000001","namespace":"publisher-account-v1","provider_id":"dmp-provider-01","subject_token":"`+strings.Repeat("ab", 32)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resolveRequest.Header.Set("Content-Type", "application/json")
	resolveResponse, err := ts.Client().Do(resolveRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, resolveResponse.Body)
	if resolveResponse.StatusCode == http.StatusInternalServerError {
		t.Fatal("resolve was cancelled by the bid-path deadline")
	}
	if resolveResponse.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("slow resolve should answer no_published_snapshot, got %d", resolveResponse.StatusCode)
	}
}

// Hold the startup log until the probe is in flight, even when Listen fails
// immediately. This keeps the test independent of goroutine scheduling.
type probeBarrier <-chan struct{}

func (started probeBarrier) Write(p []byte) (int, error) {
	select {
	case <-started:
		return len(p), nil
	case <-time.After(5 * time.Second):
		return 0, errors.New("probe did not start")
	}
}

func TestReadinessStopsOnServeExit(t *testing.T) {
	t.Run("listen failure", func(t *testing.T) { checkProbeExit(t, -1) })
	t.Run("shutdown", func(t *testing.T) { checkProbeExit(t, 0) })
}

func checkProbeExit(t *testing.T, port int) {
	t.Helper()
	started := make(chan struct{})
	finished := make(chan error, 1)
	logger := slog.New(slog.NewTextHandler(probeBarrier(started), nil))
	srv := adapterHTTP.NewServer(&config.Config{Port: port}, logger, adapterHTTP.WithReadinessCheck(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		finished <- ctx.Err()
		// A late success must not make a stopped server ready again.
		return nil
	}))
	done := make(chan error, 1)
	go func() { done <- srv.Start() }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("probe did not start")
	}
	if port == 0 {
		if err := srv.Shutdown(ctx); err != nil {
			t.Fatalf("shutdown: %v", err)
		}
		assertProbeStopped(t, srv, finished)
	}
	select {
	case err := <-done:
		if (err != nil) != (port < 0) {
			t.Fatalf("Start on port %d returned %v", port, err)
		}
	case <-ctx.Done():
		t.Fatal("Start did not return")
	}
	if port < 0 {
		assertProbeStopped(t, srv, finished)
	}
}

func assertProbeStopped(t *testing.T, srv *adapterHTTP.Server, finished <-chan error) {
	t.Helper()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("probe finished with %v, want cancellation", err)
		}
	default:
		t.Fatal("server returned while readiness probe was still running")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("ready after exit: %d", rec.Code)
	}
}

func TestShutdownBoundsWaitForUnresponsiveProbe(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := adapterHTTP.NewServer(&config.Config{}, logger, adapterHTTP.WithReadinessCheck(func(context.Context) error {
		close(started)
		<-release
		return nil
	}))
	done := make(chan error, 1)
	go func() { done <- srv.Start() }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("early server exit: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not start")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := srv.Shutdown(ctx)
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("shutdown error = %v, want context.Canceled", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server exit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after probe was released")
	}
}

func TestReadinessReflectsDependencyChecks(t *testing.T) {
	cfg := &config.Config{ServiceName: "test-dmp", Port: 8082, RequestTimeout: time.Second}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	var healthy atomic.Bool
	srv := adapterHTTP.NewServer(cfg, logger, adapterHTTP.WithReadinessCheck(func(context.Context) error {
		if !healthy.Load() {
			return errors.New("deny gate not ready: rebuilding")
		}
		return nil
	}))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ready := func() (int, map[string]string) {
		resp, err := testRequest(t, http.MethodGet, ts.URL+"/readyz", nil)
		if err != nil {
			t.Fatalf("readyz: %v", err)
		}
		defer closeTestResource(t, resp.Body)
		var body map[string]string
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return resp.StatusCode, body
	}

	if err := srv.RefreshReadiness(context.Background()); err == nil {
		t.Fatal("expected the failing check to be reported")
	}
	status, body := ready()
	if status != http.StatusServiceUnavailable || !strings.Contains(body["reason"], "rebuilding") {
		t.Fatalf("not-ready instance must expose the reason: %d %v", status, body)
	}

	healthy.Store(true)
	if err := srv.RefreshReadiness(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	status, body = ready()
	if status != http.StatusOK {
		t.Fatalf("healthy instance must be ready: %d %v", status, body)
	}

	// Losing the gate again flips readiness back off without a restart.
	healthy.Store(false)
	if err := srv.RefreshReadiness(t.Context()); err == nil {
		t.Fatal("expected unhealthy readiness check to fail")
	}
	if status, _ = ready(); status != http.StatusServiceUnavailable {
		t.Fatalf("readiness must degrade again, got %d", status)
	}
}
