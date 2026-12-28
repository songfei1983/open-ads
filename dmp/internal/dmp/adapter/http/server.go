package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/authn"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/config"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/domain"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/gate"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/internalapi"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/observability"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

// managementRequestTimeout bounds management and internal API requests, which
// read or write ClickHouse and therefore cannot use the bid-path deadline.
const managementRequestTimeout = 10 * time.Second

const readinessTimeout = 3 * time.Second

// Server wraps the standard library http.Server for DMP.
type Server struct {
	server          *http.Server
	logger          *slog.Logger
	cfg             *config.Config
	businessMetrics *observability.DMPMetrics
	metrics         *observability.Metrics
	isReady         atomic.Bool
	readyErr        atomic.Value
	readyCheck      func(context.Context) error
	probeMu         sync.Mutex
	stopping        bool
	cancelProbe     context.CancelFunc
	probeDone       chan struct{}
	control         control.Store
	snapshots       internalapi.SnapshotService
	gate            internalapi.DenyGate
	revocations     internalapi.Revocations
	retention       internalapi.RetentionService
	idempotency     internalapi.IdempotencyStoreAPI
}

// businessMetrics returns the business metric set, defaulting to the registry
// published by /metrics.
func (s *Server) businessMetricsSet() *observability.DMPMetrics {
	if s.businessMetrics != nil {
		return s.businessMetrics
	}
	return observability.NewDMPMetrics(s.metrics.Business())
}

// Option customizes the server at construction time.
type Option func(*Server)

// WithControlStore attaches the tenant-scoped definition store that backs the
// management API. Without it the admin surface answers 503.
func WithControlStore(store control.Store) Option {
	return func(s *Server) { s.control = store }
}

// WithSnapshotStore attaches the snapshot import/verification store.
func WithSnapshotStore(store *snapshot.Store) Option {
	return func(s *Server) {
		if store != nil {
			s.snapshots = store
		}
	}
}

// WithSnapshotService attaches an arbitrary snapshot service, used by tests and
// by alternative store implementations.
func WithSnapshotService(service internalapi.SnapshotService) Option {
	return func(s *Server) { s.snapshots = service }
}

// WithBusinessMetrics attaches a caller-owned business metric set, so the
// process that owns the deny gate can publish its epoch.
func WithBusinessMetrics(metrics *observability.DMPMetrics) Option {
	return func(s *Server) {
		if metrics != nil {
			s.businessMetrics = metrics
			s.metrics.SetBusiness(metrics.Registry())
		}
	}
}

// WithReadinessCheck attaches the composed readiness probe. While the check
// fails the service reports itself not ready, so traffic is never routed to an
// instance whose deny gate has not been rebuilt or whose store is unreachable.
func WithReadinessCheck(check func(context.Context) error) Option {
	return func(s *Server) { s.readyCheck = check }
}

// WithDenyGate attaches the Valkey deny gate used to admit audience lookups.
func WithDenyGate(g *gate.Gate) Option {
	return func(s *Server) {
		if g != nil {
			s.gate = g
		}
	}
}

// WithRetentionService attaches the retention worker used by the internal API.
func WithRetentionService(service internalapi.RetentionService) Option {
	return func(s *Server) {
		if service != nil {
			s.retention = service
		}
	}
}

// WithIdempotencyStore attaches the Idempotency-Key store.
func WithIdempotencyStore(store internalapi.IdempotencyStoreAPI) Option {
	return func(s *Server) {
		if store != nil {
			s.idempotency = store
		}
	}
}

// WithRevocationStore attaches the tombstone/status store.
func WithRevocationStore(store internalapi.Revocations) Option {
	return func(s *Server) {
		if store != nil {
			s.revocations = store
		}
	}
}

// NewServer initializes the HTTP server with router, middlewares, and probes.
func NewServer(cfg *config.Config, logger *slog.Logger, opts ...Option) *Server {
	s := &Server{
		logger:  logger,
		cfg:     cfg,
		metrics: &observability.Metrics{},
	}
	for _, opt := range opts {
		opt(s)
	}

	mux := http.NewServeMux()
	s.registerRoutes(mux)

	handler := s.requestIDMiddleware(s.requestDeadlineMiddleware(s.loggingMiddleware(s.recoveryMiddleware(telemetry.Route(mux)))))

	s.server = &http.Server{
		TLSConfig:         cfg.TLS.Server(),
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           telemetry.Server(handler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	s.isReady.Store(false)

	return s
}

// SetReady updates the readiness state of the server.
func (s *Server) SetReady(ready bool) {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.stopping && ready {
		return
	}
	s.isReady.Store(ready)
	if ready {
		s.readyErr.Store("")
	}
}

// RefreshReadiness runs the configured readiness checks once and records the
// outcome. The readiness loop calls it; tests call it directly.
func (s *Server) RefreshReadiness(ctx context.Context) error {
	if s.readyCheck == nil {
		s.SetReady(true)
		return nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	if err := s.readyCheck(checkCtx); err != nil {
		s.readyErr.Store(err.Error())
		s.isReady.Store(false)
		return err
	}
	s.SetReady(true)
	return nil
}

// sandboxAuthenticator binds each shared token to this data plane's tenant with
// explicit scopes. D-01 swaps it for mTLS workload identities.
func sandboxAuthenticator(cfg *config.Config) authn.Authenticator {
	if cfg.TLS != nil {
		return authn.MTLS{URIIdentities: cfg.MTLSIdentities}
	}
	all := []authn.Scope{authn.ScopeSnapshotsRead, authn.ScopeSnapshotsWrite, authn.ScopeIdentityRevoke, authn.ScopeRetentionRun}
	return authn.NewBearerAuth(
		authn.Credential{Token: cfg.InternalToken, Caller: "trusted-adapter", Tenant: cfg.AdminTenantID, Scopes: all},
		authn.Credential{Token: cfg.AdminToken, Caller: "operator", Tenant: cfg.AdminTenantID, Scopes: all},
	)
}

// Handler returns the root http.Handler for testing.
func (s *Server) Handler() http.Handler {
	return s.server.Handler
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /metrics", s.metrics.Handler)

	internalHandler := internalapi.NewHandler(internalapi.HandlerOptions{
		Authenticator:           sandboxAuthenticator(s.cfg),
		RequireResolvePrincipal: s.cfg.TLS != nil,
		Token:                   s.cfg.InternalToken,
		AdminToken:              s.cfg.AdminToken,
		TenantID:                s.cfg.AdminTenantID,
		Snapshots:               s.snapshots,
		Gate:                    s.gate,
		Revocations:             s.revocations,
		Retention:               s.retention,
		Idempotency:             s.idempotency,
		Metrics:                 s.businessMetricsSet(),
		Logger:                  s.logger,
	})
	mux.Handle("/internal/v1/", internalHandler)
	mux.Handle("/internal/v1", internalHandler)

	controlHandler := control.NewHandler(control.HandlerOptions{
		Store:  s.control,
		Token:  s.cfg.AdminToken,
		Actor:  s.cfg.AdminActor,
		Logger: s.logger,
	})
	mux.Handle("/admin/v1/", s.authorizeControl(controlHandler))
	mux.Handle("/admin/v1", s.authorizeControl(controlHandler))
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"service": s.cfg.ServiceName,
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if !s.isReady.Load() {
		payload := map[string]string{
			"status":  "not_ready",
			"service": s.cfg.ServiceName,
		}
		if reason, ok := s.readyErr.Load().(string); ok && reason != "" {
			payload["reason"] = reason
		}
		writeJSON(w, http.StatusServiceUnavailable, payload)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":         "ready",
		"service":        s.cfg.ServiceName,
		"config_version": s.cfg.ConfigVersion,
	})
}

// Start runs the HTTP server.
func (s *Server) Start() error {
	if !s.startReadiness() {
		return nil
	}
	s.logger.Info("starting DMP HTTP server", slog.String("addr", s.server.Addr))
	serveErr := securehttp.Serve(s.server)
	probeErr := waitForProbe(context.Background(), s.stopReadiness())
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("listen and serve: %w", serveErr)
	}
	return probeErr
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("shutting down DMP HTTP server")
	done := s.stopReadiness()
	if err := s.server.Shutdown(ctx); err != nil {
		return err
	}
	return waitForProbe(ctx, done)
}

// Shutdown may arrive before Start has registered the probe.
func (s *Server) startReadiness() bool {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	if s.stopping || s.probeDone != nil {
		return false
	}
	if s.readyCheck == nil {
		s.isReady.Store(true)
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancelProbe = cancel
	s.probeDone = make(chan struct{})
	go s.readinessLoop(ctx, s.probeDone)
	return true
}

func (s *Server) stopReadiness() <-chan struct{} {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	s.stopping = true
	s.isReady.Store(false)
	if s.cancelProbe != nil {
		s.cancelProbe()
	}
	return s.probeDone
}

func waitForProbe(ctx context.Context, done <-chan struct{}) error {
	if done == nil {
		return nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	select {
	case <-done:
		return nil
	case <-waitCtx.Done():
		return fmt.Errorf("stop readiness probe: %w", waitCtx.Err())
	}
}

func (s *Server) readinessLoop(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	defer s.isReady.Store(false)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := s.RefreshReadiness(ctx); err != nil && ctx.Err() == nil {
			s.logger.Warn("readiness check failed", slog.Any("error", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-ID"))
		if domain.ValidateUUID32(reqID) != nil {
			var err error
			reqID, err = domain.NewUUIDv7()
			if err != nil {
				http.Error(w, "unable to generate request ID", http.StatusInternalServerError)
				return
			}
		}

		ctx := observability.WithRequestID(r.Context(), reqID)
		w.Header().Set("X-Request-ID", reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requestDeadlineMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Every management and internal route touches ClickHouse or the deny
		// gate, so the bid-path deadline (tens of milliseconds) would cancel
		// them. Callers still bound their own side (SSP uses its auction
		// deadline); this is only the upper bound inside DMP.
		timeout := s.cfg.RequestTimeout
		if strings.HasPrefix(r.URL.Path, "/admin/") || strings.HasPrefix(r.URL.Path, "/internal/") {
			timeout = managementRequestTimeout
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}

		next.ServeHTTP(rw, r)

		duration := time.Since(start)
		reqID := observability.RequestIDFromContext(r.Context())

		s.logger.Info("http request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rw.statusCode),
			slog.Int64("duration_ms", duration.Milliseconds()),
			slog.String("request_id", reqID),
		)
		s.metrics.Observe(rw.statusCode, duration)
	})
}

func (s *Server) recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func(ctx context.Context) {
			if rec := recover(); rec != nil {
				reqID := observability.RequestIDFromContext(ctx)
				s.logger.Error("panic recovered",
					slog.Any("recover", rec),
					slog.String("request_id", reqID),
				)
				writeJSON(w, http.StatusInternalServerError, map[string]string{
					"code":       "internal_error",
					"message":    "An unexpected error occurred.",
					"request_id": reqID,
				})
			}
		}(r.Context())
		next.ServeHTTP(w, r)
	})
}

type responseWriter struct {
	http.ResponseWriter
	statusCode    int
	headerWritten bool
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.headerWritten {
		return
	}
	rw.headerWritten = true
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(body []byte) (int, error) {
	if !rw.headerWritten {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(body)
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		slog.Warn("write DMP HTTP response", "error", err)
	}
}

// authorizeControl prevents workload credentials from borrowing an operator token.
func (s *Server) authorizeControl(next http.Handler) http.Handler {
	if s.cfg.TLS == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := sandboxAuthenticator(s.cfg).Authenticate(r)
		if err != nil {
			http.Error(w, "workload identity required", http.StatusUnauthorized)
			return
		}
		if principal.Tenant != s.cfg.AdminTenantID || !principal.Allows(authn.ScopeSnapshotsWrite) {
			http.Error(w, "workload scope forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
