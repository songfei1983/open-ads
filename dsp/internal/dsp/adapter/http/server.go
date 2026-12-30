package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/audience"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/prediction"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

// SettlementStore abstracts the persistent settlement repository.
type SettlementStore interface {
	SettleReservation(ctx context.Context, params lease.SettlementParams) error
}

// WinNoticeRecorder is an optional capability of the settlement store: it
// persists non-billable win attribution.
type WinNoticeRecorder interface {
	RecordWinNotice(ctx context.Context, notice lease.WinNotice) error
}

// Server wraps the standard library http.Server for DSP.
type Server struct {
	checkContext      func([]byte) bool
	shadow            *prediction.Model
	conversionHandler http.Handler
	server            *http.Server
	logger            *slog.Logger
	cfg               *config.Config
	metrics           *observability.Metrics
	decisioner        decision.Decisioner
	adminHandler      http.Handler
	reserver          lease.Reserver
	tokenCodec        *lease.TokenCodec
	assetStore        *assets.FileStore
	settlementStore   SettlementStore
	noticeWrites      noticeWrites
	inboundSeats      map[string]config.InboundSeat
	seatNonceMu       sync.Mutex
	seatNonces        map[string]time.Time
	isReady           atomic.Bool
}

// NewServer initializes the HTTP server with router, middlewares, and probes.
func NewServer(cfg *config.Config, logger *slog.Logger) *Server {
	inboundSeats := make(map[string]config.InboundSeat, len(cfg.InboundSeats))
	for _, seat := range cfg.InboundSeats {
		inboundSeats[seat.SeatID] = seat
	}
	s := &Server{
		logger:       logger,
		cfg:          cfg,
		metrics:      &observability.Metrics{},
		decisioner:   decision.NoBidDecisioner{},
		inboundSeats: inboundSeats,
		seatNonces:   make(map[string]time.Time),
	}

	if cfg.ShadowPath != "" || cfg.ShadowDigest != "" {
		tenant := strings.ToLower(strings.ReplaceAll(cfg.AdminTenantID, "-", ""))
		model, err := prediction.OpenShadow(cfg.ShadowPath, cfg.ShadowDigest, tenant, cfg.Environment == "development")
		if err != nil {
			logger.Warn("shadow prediction disabled", "reason", err.Error())
			s.metrics.Shadow.Reject()
		} else {
			s.shadow = model
			s.metrics.Shadow.Enable(cfg.ShadowDigest)
		}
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
	s.isReady.Store(ready)
}

// Handler returns the root http.Handler for testing.
func (s *Server) Handler() http.Handler {
	return s.server.Handler
}

// Metrics returns the observability metrics instance.
func (s *Server) Metrics() *observability.Metrics {
	return s.metrics
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /advertiser/v1/conversions", func(w http.ResponseWriter, r *http.Request) {
		if s.conversionHandler == nil {
			http.NotFound(w, r)
			return
		}
		s.conversionHandler.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /metrics", s.metrics.Handler)
	mux.HandleFunc("POST /openrtb2/bid", s.handleOpenRTBBid)
	mux.HandleFunc("GET /rtb/v1/win/{bid_id}", s.handleWinNotice)
	mux.HandleFunc("POST /rtb/v1/win/{bid_id}", s.handleWinNotice)
	mux.HandleFunc("GET /rtb/v1/loss/{bid_id}", s.handleLossNotice)
	mux.HandleFunc("POST /rtb/v1/loss/{bid_id}", s.handleLossNotice)
	mux.HandleFunc("POST /rtb/v1/billable/{bid_id}", s.handleBillableNotice)
	mux.HandleFunc("GET /render/v1/{creative_id}", s.handleRender)
	mux.Handle("/admin/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.adminHandler == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"code": "admin_unavailable", "message": "management API is not configured",
			})
			return
		}
		s.adminHandler.ServeHTTP(w, r)
	}))
}

// SetAdminHandler installs a tenant-authenticated management API handler.
func (s *Server) SetAdminHandler(handler http.Handler) {
	s.adminHandler = handler
}

// SetDecisioner replaces the no-bid default before serving requests.
func (s *Server) SetDecisioner(decisioner decision.Decisioner) {
	if decisioner != nil {
		s.decisioner = decisioner
	}
}

// SetReserver configures the budget reserver used to settle reservations.
func (s *Server) SetReserver(reserver lease.Reserver) {
	s.reserver = reserver
}

// SetTokenCodec configures the AEAD codec used to seal/open reservation references.
func (s *Server) SetTokenCodec(codec *lease.TokenCodec) {
	s.tokenCodec = codec
}

// SetAssetStore attaches the immutable asset store used to serve creative renders.
func (s *Server) SetAssetStore(store *assets.FileStore) {
	s.assetStore = store
}

// SetSettlementStore configures the persistent settlement repository.
func (s *Server) SetSettlementStore(store SettlementStore) {
	s.settlementStore = store
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"status":  "ok",
		"service": s.cfg.ServiceName,
	})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	version := snapshot.CurrentVersion()
	if !s.isReady.Load() || version == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status":           "not_ready",
			"service":          s.cfg.ServiceName,
			"snapshot_version": version,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":           "ready",
		"service":          s.cfg.ServiceName,
		"snapshot_version": version,
	})
}

func (s *Server) handleOpenRTBBid(w http.ResponseWriter, r *http.Request) {
	reqID := observability.RequestIDFromContext(r.Context())
	var req openRTBRequest
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	body, readErr := io.ReadAll(r.Body)
	if readErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code":       "invalid_request",
			"message":    "invalid OpenRTB request",
			"request_id": reqID,
		})
		return
	}
	seatID := "dsp-seat-acme"
	if len(s.inboundSeats) > 0 {
		authenticated, ok := s.authenticateInboundSeat(w, r, body)
		if !ok {
			return
		}
		seatID = authenticated
	}
	if s.checkContext != nil && !s.checkContext(body) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if json.Unmarshal(body, &req) != nil || req.ID == "" || len(req.Imp) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code":       "invalid_request",
			"message":    "invalid OpenRTB request",
			"request_id": reqID,
		})
		return
	}

	input, ok := req.decisionInput(w, reqID)
	if !ok {
		return
	}
	decisionStarted := time.Now()
	input.Segments = trustedSegments(s.cfg, body, req.User, r.Header.Get(audience.Header))
	result, ok := s.decideBid(r.Context(), w, reqID, input, decisionStarted)
	if !ok {
		return
	}
	s.writeBid(w, req, seatID, result)
}

func (s *Server) writeBid(w http.ResponseWriter, req openRTBRequest, seatID string, result decision.Response) {
	var tag json.RawMessage
	impID := "1"
	if len(req.Imp) > 0 {
		var impHeader struct {
			Tag json.RawMessage `json:"tagid"`
			ID  string          `json:"id"`
		}
		if err := json.Unmarshal(req.Imp[0], &impHeader); err == nil && impHeader.ID != "" {
			impID = impHeader.ID
		}
		tag = impHeader.Tag
	} else if result.ImpressionID != "" {
		impID = result.ImpressionID
	}
	currency := result.Currency
	if currency == "" {
		currency = "USD"
	}
	ext := s.bidExtensions(result)
	bidResponse := map[string]any{
		"id": req.ID,
		"seatbid": []map[string]any{
			{
				"bid": []map[string]any{
					{
						"id":    result.BidID,
						"impid": impID,
						"price": result.Price,
						"adid":  result.CandidateLineItemID,
						"nurl":  result.WinNoticeURL,
						"burl":  result.BillableNoticeURL,
						"lurl":  result.LossNoticeURL,
						"adm":   result.AdMarkup,
						"cid":   result.CampaignID,
						"crid":  result.CreativeID,
						"w":     result.Width,
						"h":     result.Height,
						"ext":   ext,
					},
				},
				"seat": seatID,
			},
		},
		"bidid": result.BidID,
		"cur":   currency,
	}
	writeJSON(w, http.StatusOK, bidResponse)
	s.observeShadow(tag)
}

// authenticateInboundSeat enforces the per-seat contract for POST
// /openrtb2/bid when DSP_INBOUND_SEATS is configured. A valid request needs
// the seat header, a source address allowed by that seat, a fresh v1 HMAC
// signature over the exact body, and a nonce that has not been accepted
// before inside the signature window.
func (s *Server) authenticateInboundSeat(w http.ResponseWriter, r *http.Request, body []byte) (string, bool) {
	reqID := observability.RequestIDFromContext(r.Context())
	fail := func(status int, code, message string) (string, bool) {
		writeJSON(w, status, map[string]string{
			"code": code, "message": message, "request_id": reqID,
		})
		return "", false
	}
	seatID := strings.TrimSpace(r.Header.Get(requestauth.HeaderSeatID))
	if seatID == "" {
		return fail(http.StatusUnauthorized, "seat_required", "X-OpenAds-Seat-ID is required")
	}
	seat, ok := s.inboundSeats[seatID]
	if !ok {
		return fail(http.StatusUnauthorized, "unknown_seat", "seat is not registered with this DSP")
	}
	if !inboundSeatIPAllowed(seat, r.RemoteAddr) {
		return fail(http.StatusForbidden, "source_ip_not_allowed", "source address is not allowed for this seat")
	}
	if !requestauth.HasAnySignature(r) {
		return fail(http.StatusUnauthorized, "signature_required", "OpenAds request signature is required")
	}
	now := time.Now().UTC()
	nonce, err := requestauth.Verify(r, body, []byte(seat.APIKey), now, s.cfg.InboundSignatureTTL)
	if err != nil {
		if errors.Is(err, requestauth.ErrTimestamp) {
			return fail(http.StatusUnauthorized, "signature_expired", "request timestamp is outside the allowed window")
		}
		return fail(http.StatusUnauthorized, "invalid_signature", "OpenAds request signature is invalid")
	}
	if !s.acceptInboundSeatNonce(seatID, nonce, now) {
		return fail(http.StatusUnauthorized, "signature_replayed", "request nonce has already been used")
	}
	return seatID, true
}

func (s *Server) acceptInboundSeatNonce(seatID, nonce string, now time.Time) bool {
	s.seatNonceMu.Lock()
	defer s.seatNonceMu.Unlock()
	key := seatID + "\x00" + nonce
	if expiry, ok := s.seatNonces[key]; ok && expiry.After(now) {
		return false
	}
	if len(s.seatNonces) >= 4096 {
		for existing, expiry := range s.seatNonces {
			if !expiry.After(now) {
				delete(s.seatNonces, existing)
			}
		}
	}
	s.seatNonces[key] = now.Add(s.cfg.InboundSignatureTTL)
	return true
}

func inboundSeatIPAllowed(seat config.InboundSeat, remoteAddr string) bool {
	if len(seat.AllowedNets) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, network := range seat.AllowedNets {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// handleRender serves the underlying asset of an active published creative.
// The identity check always goes through the in-process snapshot and the
// content-addressed store, never through request-controlled claims.
func (s *Server) handleRender(w http.ResponseWriter, r *http.Request) {
	creativeID := r.PathValue("creative_id")
	if domain.ValidateUUID32(creativeID) != nil || creativeID != strings.ToLower(creativeID) {
		http.NotFound(w, r)
		return
	}
	manifest, _, err := snapshot.LoadCurrent()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	creative, ok := manifest.Creatives[creativeID]
	if !ok || !creative.Active {
		http.NotFound(w, r)
		return
	}
	asset := creative.AssetMeta
	if asset.Hash == "" || !strings.Contains(asset.MIMEType, "image/") {
		http.NotFound(w, r)
		return
	}
	if s.assetStore == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code": "asset_store_unavailable", "message": "creative rendering is not configured",
		})
		return
	}
	tenant := strings.ToLower(strings.ReplaceAll(s.cfg.AdminTenantID, "-", ""))
	if tenant == "" {
		http.NotFound(w, r)
		return
	}
	reader, size, err := s.assetStore.Open(r.Context(), tenant, strings.ToLower(asset.Hash))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func(ctx context.Context) {
		if err := reader.Close(); err != nil {
			s.logger.DebugContext(ctx, "close rendered asset", "error", err)
		}
	}(r.Context())
	w.Header().Set("Content-Type", strings.ToLower(asset.MIMEType))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Content-addressed objects are immutable; allow aggressive caching.
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	if size >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", size))
	}
	if _, err := io.Copy(w, reader); err != nil {
		// Headers are already committed; the truncated body signals failure.
		s.logger.Warn("failed to stream rendered asset", slog.String("creative", creativeID), slog.Any("error", err))
	}
}

func (s *Server) handleWinNotice(w http.ResponseWriter, r *http.Request) {
	// Win notice (nurl) records win status without altering held budget or spend.
	bidID := r.PathValue("bid_id")
	ref := r.URL.Query().Get("ref")
	if ref == "" || s.tokenCodec == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	claims, err := s.tokenCodec.Open(ref, time.Now().UTC())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code": "invalid_token", "message": "invalid or expired reservation token",
		})
		return
	}
	if claims.BidID != "" && bidID != "" && claims.BidID != bidID {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code": "invalid_request", "message": "bid_id does not match reservation token",
		})
		return
	}
	if recorder, ok := s.settlementStore.(WinNoticeRecorder); ok {
		ctx, cancel := noticeContext(r.Context())
		defer cancel()
		notice := lease.WinNotice{
			ReservationID: claims.ReservationID,
			LineItemID:    claims.LineItemID,
			AuctionID:     claims.AuctionID,
			BidID:         bidID,
			ImpID:         claims.ImpressionID,
			Currency:      claims.Currency,
		}
		if err := s.noticeWrites.commit(ctx, "win", bidID, ref, func() error {
			return recorder.RecordWinNotice(ctx, notice)
		}); err != nil {
			s.logger.Warn("failed to record win notice", "caller_canceled", r.Context().Err() != nil, "deadline_exceeded", errors.Is(err, context.DeadlineExceeded))
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "win_record_failed"})
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleLossNotice(w http.ResponseWriter, r *http.Request) {
	bidID, refToken := s.lossIdentifiers(r)
	var claims lease.ReservationClaims
	var err error
	if s.tokenCodec != nil && refToken != "" {
		claims, err = s.tokenCodec.Open(refToken, time.Now().UTC())
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"code": "invalid_token", "message": "invalid or expired reservation token",
			})
			return
		}
	}

	if claims.BidID != "" && (claims.BidID != bidID || claims.BidID != r.PathValue("bid_id")) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request", "message": "bid_id does not match reservation token"})
		return
	}
	resID := claims.ReservationID
	if resID == "" {
		resID = bidID
	}

	if s.settlementStore != nil && claims.ReservationID != "" {
		if !s.persistLoss(w, r, claims, bidID, refToken) {
			return
		}
	}
	if s.reserver != nil && resID != "" {
		if _, err := s.reserver.Settle(resID, lease.OutcomeLoss, 0, time.Now().UTC()); err != nil {
			s.logger.DebugContext(r.Context(), "loss reservation release failed")
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleBillableNotice(w http.ResponseWriter, r *http.Request) {
	var req billableNotice
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.EventID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code": "invalid_request", "message": "invalid billable notice body or missing event_id",
		})
		return
	}
	bidID := r.PathValue("bid_id")
	if bidID == "" {
		bidID = req.BidID
	}

	claims, ok := s.billableClaims(w, req, bidID)
	if !ok {
		return
	}
	resID := claims.ReservationID
	if resID == "" {
		resID = req.ReservationRef
		if resID == "" {
			resID = bidID
		}
	}

	occurredAt := req.eventTime()
	// The contract fixes the source event key in the body; falling back to the
	// event id would let a caller re-key the same impression into a new charge.
	sourceKey := strings.TrimSpace(req.SourceEventKey)
	if sourceKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code": "invalid_request", "message": "source_event_key is required",
		})
		return
	}

	if s.settlementStore != nil && claims.ReservationID != "" {
		if !s.persistBillable(r.Context(), w, req, claims, bidID, sourceKey, occurredAt) {
			return
		}
	}

	if s.reserver != nil && resID != "" {
		_, err := s.reserver.Settle(resID, lease.OutcomeBillable, domain.Micros(req.AmountMicros), time.Now().UTC())
		if err != nil && errors.Is(err, lease.ErrReservationConflict) {
			writeJSON(w, http.StatusConflict, map[string]string{
				"code": "reservation_conflict", "message": err.Error(),
			})
			return
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// Start runs the HTTP server.
func (s *Server) Start() error {
	s.logger.Info("starting DSP HTTP server", slog.String("addr", s.server.Addr))
	if err := securehttp.Serve(s.server); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen and serve: %w", err)
	}
	return nil
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("shutting down DSP HTTP server")
	s.isReady.Store(false)
	return s.server.Shutdown(ctx)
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
		if r.URL.Path != "/openrtb2/bid" {
			next.ServeHTTP(w, r)
			return
		}
		deadline := time.Now().Add(s.cfg.BidTimeout)
		if ms, err := strconv.ParseInt(r.Header.Get(securehttp.BidDeadlineHeader), 10, 64); err == nil && ms > 0 {
			// Leave a small window for the no-bid response before the SSP closes the connection.
			peer := time.UnixMilli(ms)
			// Reserve up to 5 ms for returning the result on longer calls, retaining
			// the original 2 ms margin for short peer budgets.
			margin := min(5*time.Millisecond, max(2*time.Millisecond, time.Until(peer)/5))
			if peer := peer.Add(-margin); peer.Before(deadline) {
				deadline = peer
			}
		}
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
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

		s.logger.Log(r.Context(), securehttp.AccessLevel(r.URL.Path, rw.statusCode, time.Since(start)), "http request",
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
		slog.Debug("write DSP JSON response", "error", err)
	}
}

// SetConversionHandler attaches the optional signed advertiser endpoint before startup.
func (s *Server) SetConversionHandler(h http.Handler) { s.conversionHandler = h }

func trustedSegments(cfg *config.Config, body, user []byte, sig string) map[string]bool {
	if len(user) == 0 || !audience.Verify(cfg.AudienceKey, cfg.AdminTenantID, body, sig, time.Now()) {
		return nil
	}
	var parsed struct {
		Data []struct {
			ID      string `json:"id"`
			Segment []struct {
				ID string `json:"id"`
			} `json:"segment"`
		} `json:"data"`
	}
	if json.Unmarshal(user, &parsed) != nil || len(parsed.Data) != 1 {
		return nil
	}
	source := parsed.Data[0]
	if source.ID != "openads-dmp" || len(source.Segment) == 0 || len(source.Segment) > 100 {
		return nil
	}
	ids := make(map[string]bool, len(source.Segment))
	for _, seg := range source.Segment {
		if !audience.Valid(seg.ID) {
			return nil
		}
		ids[seg.ID] = true
	}
	return ids
}

type openRTBRequest struct {
	ID   string            `json:"id"`
	Imp  []json.RawMessage `json:"imp"`
	Cur  []string          `json:"cur"`
	User json.RawMessage   `json:"user"`
	Site *struct {
		Domain string `json:"domain"`
		Page   string `json:"page"`
	} `json:"site"`
}

func (req *openRTBRequest) decisionInput(w http.ResponseWriter, reqID string) (decision.Request, bool) {
	var banner struct {
		Banner *struct {
			Width  int `json:"w"`
			Height int `json:"h"`
		} `json:"banner"`
		Video *struct {
			Width     int      `json:"w"`
			Height    int      `json:"h"`
			Min       int      `json:"minduration"`
			Max       int      `json:"maxduration"`
			MIMEs     []string `json:"mimes"`
			Protocols []int    `json:"protocols"`
		} `json:"video"`
	}
	if err := json.Unmarshal(req.Imp[0], &banner); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code":       "invalid_request",
			"message":    "invalid OpenRTB impression",
			"request_id": reqID,
		})
		return decision.Request{}, false
	}
	if banner.Banner != nil && banner.Video != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code": "invalid_request", "message": "impression has multiple media types", "request_id": reqID,
		})
		return decision.Request{}, false
	}
	var video *decision.VideoRequest
	if v := banner.Video; v != nil {
		video = &decision.VideoRequest{Width: v.Width, Height: v.Height, MinSeconds: v.Min,
			MaxSeconds: v.Max, MIMEs: v.MIMEs, Protocols: v.Protocols}
	}
	var siteDomain, sitePage string
	if req.Site != nil {
		siteDomain, sitePage = req.Site.Domain, req.Site.Page
	}
	var bannerWidth, bannerHeight int
	if banner.Banner != nil {
		bannerWidth, bannerHeight = banner.Banner.Width, banner.Banner.Height
	}
	return decision.Request{
		ID:              req.ID,
		ImpressionCount: len(req.Imp),
		SiteDomain:      siteDomain,
		SitePage:        sitePage,
		BannerWidth:     bannerWidth,
		BannerHeight:    bannerHeight,
		Video:           video,
		Currencies:      req.Cur,
	}, true
}

func (s *Server) decideBid(ctx context.Context, w http.ResponseWriter, reqID string, input decision.Request, decisionStarted time.Time) (decision.Response, bool) {
	var result decision.Response
	err := decisionContextError(ctx)
	if err == nil {
		result, err = s.decisioner.Decide(ctx, input)
	}
	decisionErr := err
	if decisionErr == nil {
		decisionErr = decisionContextError(ctx)
	}
	duration := time.Since(decisionStarted)
	s.metrics.ObserveDecision(result.Candidate, decisionErr != nil || result.NoBid, decisionErr, duration)
	if errors.Is(decisionErr, context.Canceled) {
		deadline, _ := ctx.Deadline()
		s.logger.WarnContext(ctx, "bid decision canceled", "request_id", reqID,
			"candidate", result.Candidate, "held", result.ReservationID != "",
			"decision_us", duration.Microseconds(), "remaining_us", time.Until(deadline).Microseconds())
	}
	if decisionErr != nil || result.NoBid {
		// The bid has never been published, so no downstream loss notice
		// can release a successful hold that raced the request deadline.
		if err == nil && !result.NoBid && result.ReservationID != "" && s.reserver != nil {
			if _, releaseErr := s.reserver.Settle(result.ReservationID, lease.OutcomeLoss, 0, time.Now().UTC()); releaseErr != nil {
				s.logger.Warn("unpublished bid release failed", "request_id", reqID)
			}
		}
		nbr := result.NoBidReason
		if nbr == 0 {
			nbr = 2
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":  input.ID,
			"nbr": nbr,
		})
		return result, false
	}

	return result, true
}

func (s *Server) bidExtensions(result decision.Response) map[string]any {
	ext := map[string]any{
		"reservation_id": result.ReservationID,
	}
	if result.ReservationToken != "" {
		ext["reservation_ref"] = result.ReservationToken
		if _, ok := s.settlementStore.(WinNoticeRecorder); ok && s.tokenCodec != nil {
			ext["notice_replay_safe"] = true
		}
	}
	// The SSP verifies these against its synced creative whitelist before the
	// bid can win, so they must describe the immutable asset exactly.
	ext["openads"] = map[string]any{
		"asset_ref":       result.AssetRef,
		"asset_sha256":    result.AssetSHA256,
		"asset_width_px":  result.AssetWidth,
		"asset_height_px": result.AssetHeight,
		"landing_url":     result.LandingURL,
	}

	return ext
}

func (s *Server) observeShadow(tag json.RawMessage) {
	if s.shadow != nil {
		started := time.Now()
		var id string
		if len(tag) <= 194 {
			if err := json.Unmarshal(tag, &id); err != nil {
				id = ""
			}
		}
		ctr, cvr, ok := s.shadow.Score(id)
		s.metrics.Shadow.Observe(ctr, cvr, ok, s.shadow.Cold(id), time.Since(started))
	}
}

func (s *Server) persistLoss(w http.ResponseWriter, r *http.Request, claims lease.ReservationClaims, bidID, refToken string) bool {
	params := lease.SettlementParams{
		TenantID:       claims.TenantID,
		ReservationID:  claims.ReservationID,
		Outcome:        lease.OutcomeLoss,
		ActualAmount:   0,
		Currency:       claims.Currency,
		SourceEventKey: "loss:" + bidID,
		Demands:        claims.Demands,
		LeaseIDs:       claims.LeaseIDs,
		BidID:          bidID,
		AuctionID:      claims.AuctionID,
		ImpID:          claims.ImpressionID,
	}
	settlementCtx, cancel := noticeContext(r.Context())
	defer cancel()
	err := s.noticeWrites.commit(settlementCtx, "loss", bidID, refToken, func() error {
		started := time.Now()
		storeErr := s.settlementStore.SettleReservation(settlementCtx, params)
		s.metrics.ObserveLossSettlement(time.Since(started), storeErr)
		return storeErr
	})
	if err != nil {
		switch {
		case errors.Is(err, lease.ErrReservationConflict):
			writeJSON(w, http.StatusConflict, map[string]string{
				"code": "reservation_conflict", "message": err.Error(),
			})
		case errors.Is(err, lease.ErrSettlementExpired):
			writeJSON(w, http.StatusGone, map[string]string{
				"code": "settlement_expired", "message": "notice arrived after the settlement grace window",
			})
		case errors.Is(err, lease.ErrInvalidSettlement):
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{
				"code": "invalid_settlement", "message": err.Error(),
			})
		default:
			kind := "storage"
			switch {
			case errors.Is(err, context.DeadlineExceeded), errors.Is(settlementCtx.Err(), context.DeadlineExceeded):
				kind = "deadline"
			case errors.Is(err, context.Canceled):
				kind = "canceled"
			}
			s.logger.Warn("loss settlement failed", "error_class", kind, "caller_canceled", r.Context().Err() != nil)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"code": "settlement_failed", "message": "loss settlement failed"})
		}
		return false
	}
	return true
}

type billableNotice struct {
	EventID        string `json:"event_id"`
	SourceEventKey string `json:"source_event_key"`
	AuctionID      string `json:"auction_id"`
	BidID          string `json:"bid_id"`
	ImpID          string `json:"imp_id"`
	ReservationRef string `json:"reservation_ref"`
	AmountMicros   int64  `json:"amount_micros"`
	Currency       string `json:"currency"`
	OccurredAt     string `json:"occurred_at"`
}

func (s *Server) billableClaims(w http.ResponseWriter, req billableNotice, bidID string) (lease.ReservationClaims, bool) {
	var claims lease.ReservationClaims
	if s.tokenCodec != nil && req.ReservationRef != "" {
		var err error
		claims, err = s.tokenCodec.Open(req.ReservationRef, time.Now().UTC())
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"code": "invalid_token", "message": "invalid or expired reservation token",
			})
			return claims, false
		}
		if claims.BidID != "" && bidID != "" && claims.BidID != bidID {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"code": "invalid_request", "message": "bid_id does not match reservation token",
			})
			return claims, false
		}
		if req.AmountMicros > claims.ReservedMicros {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"code": "invalid_amount", "message": "billable amount exceeds reserved maximum risk",
			})
			return claims, false
		}
		if req.Currency != "" && claims.Currency != "" && req.Currency != claims.Currency {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"code": "currency_mismatch", "message": "currency does not match reservation",
			})
			return claims, false
		}
	}

	return claims, true
}

func (s *Server) persistBillable(ctx context.Context, w http.ResponseWriter, req billableNotice, claims lease.ReservationClaims, bidID, sourceKey string, occurredAt time.Time) bool {
	params := lease.SettlementParams{
		TenantID:       claims.TenantID,
		ReservationID:  claims.ReservationID,
		Outcome:        lease.OutcomeBillable,
		ActualAmount:   domain.Micros(req.AmountMicros),
		Currency:       req.Currency,
		SourceEventKey: sourceKey,
		Demands:        claims.Demands,
		LeaseIDs:       claims.LeaseIDs,
		EventID:        req.EventID,
		AuctionID:      req.AuctionID,
		BidID:          bidID,
		ImpID:          req.ImpID,
		OccurredAt:     occurredAt,
	}
	if err := s.settlementStore.SettleReservation(ctx, params); err != nil {
		switch {
		case errors.Is(err, lease.ErrReservationConflict):
			writeJSON(w, http.StatusConflict, map[string]string{
				"code": "reservation_conflict", "message": err.Error(),
			})
		case errors.Is(err, lease.ErrSettlementExpired):
			writeJSON(w, http.StatusGone, map[string]string{
				"code": "settlement_expired", "message": "notice arrived after the settlement grace window",
			})
		case errors.Is(err, lease.ErrInvalidSettlement):
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{
				"code": "invalid_settlement", "message": err.Error(),
			})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{
				"code": "settlement_failed", "message": err.Error(),
			})
		}
		return false
	}
	return true
}

func (s *Server) lossIdentifiers(r *http.Request) (string, string) {
	bidID := r.PathValue("bid_id")
	refToken := r.URL.Query().Get("ref")
	if r.Body != nil {
		var reqBody struct {
			AuctionID      string `json:"auction_id"`
			BidID          string `json:"bid_id"`
			LossReason     int    `json:"loss_reason"`
			LossReasonText string `json:"loss_reason_text"`
			ReservationRef string `json:"reservation_ref"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&reqBody); err != nil && !errors.Is(err, io.EOF) {
			// Keep any fields decoded before a type error, as well as path and query fallbacks.
			s.logger.DebugContext(r.Context(), "incomplete optional loss body")
		}
		if reqBody.ReservationRef != "" {
			refToken = reqBody.ReservationRef
		}
		if reqBody.BidID != "" {
			bidID = reqBody.BidID
		}
	}

	return bidID, refToken
}

func (req billableNotice) eventTime() time.Time {
	occurredAt := time.Now().UTC()
	if req.OccurredAt != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, req.OccurredAt); err == nil {
			occurredAt = parsed
		} else if parsed, err := time.Parse(time.RFC3339, req.OccurredAt); err == nil {
			occurredAt = parsed
		}
	}
	return occurredAt
}

func decisionContextError(ctx context.Context) error {
	err := ctx.Err()
	// Never start recall or reserve budget after expiry, even if the timer is queued.
	// Preserve a cancellation already delivered by the transport.
	if deadline, ok := ctx.Deadline(); ok && err == nil && !time.Now().Before(deadline) {
		err = context.DeadlineExceeded
	}
	return err
}
