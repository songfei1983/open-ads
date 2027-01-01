package http

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/dmp"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/limiter"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/noticeoutbox"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

// Server wraps the standard library http.Server for the SSP.
type Server struct {
	registerMint    func(context.Context, token.EventClaims, string) error
	project         func([]byte, string, *supplyRequest) int
	server          *http.Server
	logger          *slog.Logger
	cfg             *config.Config
	metrics         *observability.Metrics
	engine          *auction.Engine
	codec           *token.Codec
	tracker         *render.Tracker
	ledger          *ledger.Store
	noticeQueue     *noticeoutbox.Store
	renderer        *render.Renderer
	dmp             *dmp.Adapter
	adminHandler    http.Handler
	internalHandler http.Handler
	partnerHandler  http.Handler
	limiter         *limiter.Limiter
	auctionSlots    chan struct{}
	nonceMu         sync.Mutex
	nonces          map[string]time.Time
	sharedValkey    sharedValkeyClient
	isReady         atomic.Bool
}

type sharedValkeyClient interface {
	Do(ctx context.Context, args ...string) (any, error)
}

// SetSharedValkey makes Supply token buckets and the signature nonce ledger
// shared across SSP replicas through Valkey. It must be called before serving.
func (s *Server) SetSharedValkey(client sharedValkeyClient) {
	s.sharedValkey = client
	s.limiter.SetRemote(client)
}

// NewServer initializes the HTTP server with routing, middleware and probes.
func NewServer(cfg *config.Config, logger *slog.Logger) *Server {
	s := &Server{
		logger:  logger,
		cfg:     cfg,
		metrics: &observability.Metrics{},
		limiter: limiter.New(),
		nonces:  make(map[string]time.Time),
	}
	if cfg.MaxInflightAuctions > 0 {
		s.auctionSlots = make(chan struct{}, cfg.MaxInflightAuctions)
	}
	engineOptions := []auction.Option{auction.WithClientTLS(cfg.TLS.Client())}
	engineOptions = append(engineOptions, auction.WithBidderQPSLimiter(s.limiter))
	if cfg.DSPCircuitBreakerFailures > 0 && cfg.DSPCircuitBreakerCooldown > 0 {
		engineOptions = append(engineOptions, auction.WithDSPCircuitBreaker(cfg.DSPCircuitBreakerFailures, cfg.DSPCircuitBreakerCooldown))
	}
	if cfg.AllowPrivateCallbacks {
		engineOptions = append(engineOptions, auction.AllowPrivateTargets())
	}
	s.engine = auction.NewEngine(s.metrics, logger, engineOptions...)
	s.engine.AudienceKey = cfg.AudienceKey
	s.engine.AudienceTenant = cfg.AdminTenantID
	s.engine.AudienceURL = cfg.DSPURL + "/openrtb2/bid"
	if cfg.DSPBidSigningSecret != "" {
		s.engine.BidSigningSecret = []byte(cfg.DSPBidSigningSecret)
	}
	if cfg.DSPCallbackSigningSecret != "" {
		s.engine.NoticeSigningSecret = []byte(cfg.DSPCallbackSigningSecret)
	}

	mux := http.NewServeMux()
	s.registerRoutes(mux)
	handler := s.requestIDMiddleware(s.ingressDeadlineMiddleware(s.loggingMiddleware(s.recoveryMiddleware(telemetry.Route(mux)))))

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

// SetReady updates the readiness state.
func (s *Server) SetReady(ready bool) { s.isReady.Store(ready) }

// SetTokenCodec installs the AEAD codec used for render, click and event tokens.
func (s *Server) SetTokenCodec(codec *token.Codec) {
	s.codec = codec
	s.tracker = &render.Tracker{Codec: codec, TenantID: s.cfg.AdminTenantID, Metrics: s.metrics}
	if s.ledger != nil {
		s.tracker.Store = s.ledger
	}
	if s.renderer != nil {
		s.renderer.Codec = codec
	}
}

// SetLedger installs the impression ledger. Without it impressions are rejected
// instead of being silently deduplicated in memory.
func (s *Server) SetLedger(store *ledger.Store) {
	s.ledger = store
	if s.tracker != nil {
		s.tracker.Store = nil
		if store != nil {
			s.tracker.Store = store
		}
	}
}

// SetNoticeOutbox installs durable win/loss notice delivery. When it is not
// installed, finalizeAuction preserves the legacy in-process best-effort path.
func (s *Server) SetNoticeOutbox(store *noticeoutbox.Store) { s.noticeQueue = store }

// SetRenderer installs the read-only creative renderer.
func (s *Server) SetRenderer(renderer *render.Renderer) { s.renderer = renderer }

// SetDMPAdapter installs the audience resolver.
func (s *Server) SetDMPAdapter(adapter *dmp.Adapter) { s.dmp = adapter }

// SetAdminHandler installs the tenant-authenticated management API.
func (s *Server) SetAdminHandler(handler http.Handler) { s.adminHandler = handler }

// SetInternalHandler installs the DSP-facing internal API.
func (s *Server) SetInternalHandler(handler http.Handler) { s.internalHandler = handler }

// SetPartnerHandler installs the DSP partner creative self-service API.
func (s *Server) SetPartnerHandler(handler http.Handler) { s.partnerHandler = handler }

// Handler returns the wrapped handler for tests.
func (s *Server) Handler() http.Handler { return s.server.Handler }

// Metrics returns the observability instance.
func (s *Server) Metrics() *observability.Metrics { return s.metrics }

// RateLimiter returns the process-shared token-bucket limiter. Configuration
// projections such as the partner creative API use the same cross-replica
// limiter instance as Supply and bidder QPS quotas.
func (s *Server) RateLimiter() *limiter.Limiter { return s.limiter }

// NoticeHTTPClient returns the hardened client used for nurl/lurl delivery.
func (s *Server) NoticeHTTPClient() *http.Client { return s.engine.NoticeClient }

// NoticeTimeout returns the per-notice HTTP timeout.
func (s *Server) NoticeTimeout() time.Duration { return s.engine.NoticeTimeout }

func (s *Server) registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /metrics", s.metrics.Handler)
	mux.HandleFunc("POST /openrtb2/auction", s.handleOpenRTBAuction)
	mux.HandleFunc("/sdk/v1/ad-requests", s.handleAdRequests)
	mux.HandleFunc("POST /sdk/v1/traces", s.handleBrowserTrace)
	mux.HandleFunc("POST /sdk/v1/impressions", s.handleImpression)
	mux.HandleFunc("POST /sdk/v1/viewability", func(w http.ResponseWriter, r *http.Request) { s.tracker.HandleView(w, r) })
	mux.HandleFunc("POST /internal/v1/supply/impressions", s.handleSupplyImpression)
	mux.HandleFunc("GET /render/v1/assets/{token}", s.handleRenderAsset)
	mux.HandleFunc("GET /render/v1/{token}", s.handleRender)
	mux.HandleFunc("GET /click/v1/{token}", s.handleClick)
	mux.HandleFunc("GET /sdk/v1/openads-sdk.js", s.handleSDK)
	mux.HandleFunc("GET /sdk/v1/openads-video.js", s.handleSDK)
	mux.HandleFunc("GET /sdk/v1/openads-tag.js", s.handleSDK)
	mux.Handle("/admin/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.adminHandler == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "admin_unavailable", "message": "management API is not configured"})
			return
		}
		s.adminHandler.ServeHTTP(w, r)
	}))
	mux.Handle("/internal/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.internalHandler == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "internal_unavailable", "message": "internal API is not configured"})
			return
		}
		s.internalHandler.ServeHTTP(w, r)
	}))
	mux.Handle("/partner/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.partnerHandler == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "partner_unavailable", "message": "partner creative API is not configured"})
			return
		}
		s.partnerHandler.ServeHTTP(w, r)
	}))
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": s.cfg.ServiceName})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	version := snapshot.CurrentVersion()
	if !s.isReady.Load() || version == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "not_ready", "service": s.cfg.ServiceName, "config_version": version,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ready", "service": s.cfg.ServiceName, "config_version": version,
	})
}

type supplyRequest struct {
	lookup     func(context.Context)
	contextual *auction.ContextBid
	ID         string `json:"id"`
	Imp        []struct {
		ID     string `json:"id"`
		TagID  string `json:"tagid"`
		Banner struct {
			W int `json:"w"`
			H int `json:"h"`
		} `json:"banner"`
		Video *struct {
			W         int      `json:"w"`
			H         int      `json:"h"`
			MIMEs     []string `json:"mimes"`
			Protocols []int    `json:"protocols"`
			Min       int      `json:"minduration"`
			Max       int      `json:"maxduration"`
		} `json:"video"`
	} `json:"imp"`
	Site *struct {
		Domain string `json:"domain"`
		Page   string `json:"page"`
	} `json:"site"`
	TMax int      `json:"tmax"`
	Cur  []string `json:"cur"`
	// Privacy/identity context is accepted as opaque OpenRTB JSON and forwarded
	// unchanged to bidders. The SSP does not inspect identifiers or infer consent.
	User   json.RawMessage `json:"user"`
	Device json.RawMessage `json:"device"`
	Regs   json.RawMessage `json:"regs"`
}

func (s *Server) handleOpenRTBAuction(w http.ResponseWriter, r *http.Request) {
	reqID := observability.RequestIDFromContext(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	if s.auctionSlots != nil {
		select {
		case s.auctionSlots <- struct{}{}:
			defer func() { <-s.auctionSlots }()
		default:
			w.Header().Set("Retry-After", "1")
			writeAPIError(w, http.StatusServiceUnavailable, "overloaded", "auction concurrency budget exhausted", reqID)
			return
		}
	}
	manifest, _, err := snapshot.Current()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "config_unavailable", "no published SSP configuration", reqID)
		return
	}
	s.servePublishedSupply(w, r, manifest, reqID)
}

func (s *Server) servePublishedSupply(w http.ResponseWriter, r *http.Request, manifest *snapshot.Manifest, reqID string) {
	endpoint, credential, ok := s.authenticateSupply(w, r, manifest, reqID)
	if !ok {
		return
	}
	property, ok := manifest.Properties[endpoint.PropertyID]
	if !ok {
		writeAPIError(w, http.StatusServiceUnavailable, "config_unavailable", "supply endpoint has no property", reqID)
		return
	}
	request, ok := s.decodeSupply(w, r, endpoint, credential, reqID)
	if !ok {
		return
	}
	placement, ok := supplyPlacement(w, manifest, endpoint, request, reqID)
	if !ok {
		return
	}
	siteDomain, sitePage, ok := supplySite(w, r, property, endpoint, request, placement, reqID)
	if !ok {
		return
	}
	if request.lookup != nil {
		request.lookup(r.Context())
	}
	s.runSupplyAuction(w, r, manifest, placement, request, auction.Request{
		MediaType: placement.MediaType, VideoMinSeconds: 1, VideoMaxSeconds: 120,
		PlacementID: placement.ID, SupplyEndpointID: endpoint.ID,
		SiteDomain: normalizeDomain(siteDomain), SitePage: sitePage,
		Width: placement.Width, Height: placement.Height, Currency: placement.Currency,
		FloorCPMMicros: placement.FloorCPMMicros, TMax: s.cfg.AuctionTimeout,
		ContextBid: request.contextual, User: request.User, Device: request.Device, Regs: request.Regs,
	}, reqID)
}

func (s *Server) authenticateSupply(w http.ResponseWriter, r *http.Request, manifest *snapshot.Manifest, reqID string) (snapshot.SupplyEndpoint, string, bool) {
	credential := strings.TrimSpace(r.Header.Get("X-Supply-Key"))
	if credential == "" {
		credential = bearerToken(r)
	}
	if credential == "" {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "supply credential required", reqID)
		return snapshot.SupplyEndpoint{}, "", false
	}
	endpoint, ok := manifest.SupplyByCredentialHash(snapshot.HashSHA256Hex(credential))
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "supply credential is not valid", reqID)
		return snapshot.SupplyEndpoint{}, "", false
	}
	if !s.supplyIPAllowed(r) {
		writeAPIError(w, http.StatusForbidden, "source_ip_not_allowed", "source IP is not allowlisted for Supply", reqID)
		return snapshot.SupplyEndpoint{}, "", false
	}
	if !s.limiter.AllowContext(r.Context(), "supply:"+endpoint.ID, endpoint.RateLimitPerSecond) {
		w.Header().Set("Retry-After", "1")
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "supply request rate exceeded", reqID)
		return snapshot.SupplyEndpoint{}, "", false
	}
	return endpoint, credential, true
}
func (s *Server) decodeSupply(w http.ResponseWriter, r *http.Request, endpoint snapshot.SupplyEndpoint, credential, reqID string) (supplyRequest, bool) {
	var request supplyRequest
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "a single valid OpenRTB impression is required", reqID)
		return supplyRequest{}, false
	}
	if !s.verifySupplySignature(w, r, endpoint, credential, body, reqID) {
		return supplyRequest{}, false
	}
	if err := json.Unmarshal(body, &request); err != nil || request.ID == "" || len(request.ID) > 128 || len(request.Imp) != 1 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "a single valid OpenRTB impression is required", reqID)
		return supplyRequest{}, false
	}
	if s.project != nil {
		if code := s.project(body, endpoint.ID, &request); code != 0 {
			w.WriteHeader(code)
			return supplyRequest{}, false
		}
	}
	return request, true
}
func supplyPlacement(w http.ResponseWriter, manifest *snapshot.Manifest, endpoint snapshot.SupplyEndpoint, request supplyRequest, reqID string) (snapshot.Placement, bool) {
	imp := request.Imp[0]
	placement, ok := manifest.Supports(imp.TagID)
	if !ok {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "tagid does not identify an active placement", reqID)
		return snapshot.Placement{}, false
	}
	if placement.PropertyID != endpoint.PropertyID {
		writeAPIError(w, http.StatusForbidden, "supply_mismatch", "placement is not authorized for this supply endpoint", reqID)
		return snapshot.Placement{}, false
	}
	if placement.MediaType == "video" {
		if imp.Video == nil || imp.Banner.W != 0 || imp.Banner.H != 0 || imp.Video.W != placement.Width || imp.Video.H != placement.Height {
			writeAPIError(w, http.StatusBadRequest, "invalid_request", "video size does not match the placement", reqID)
			return snapshot.Placement{}, false
		}
	} else if imp.Video != nil || imp.Banner.W != placement.Width || imp.Banner.H != placement.Height {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "impression size does not match the placement", reqID)
		return snapshot.Placement{}, false
	}
	return placement, true
}
func supplySite(w http.ResponseWriter, r *http.Request, property snapshot.Property, endpoint snapshot.SupplyEndpoint, request supplyRequest, placement snapshot.Placement, reqID string) (string, string, bool) {
	var siteDomain, sitePage string
	if request.Site != nil {
		siteDomain, sitePage = request.Site.Domain, request.Site.Page
	}
	if property.ExternalID != "" {
		expected := normalizeDomain(property.ExternalID)
		if siteDomain == "" && sitePage != "" {
			if parsed, parseErr := url.Parse(sitePage); parseErr == nil {
				siteDomain = parsed.Hostname()
			}
		}
		if normalizeDomain(siteDomain) != expected {
			writeAPIError(w, http.StatusForbidden, "supply_mismatch", "site does not match the supply profile", reqID)
			return "", "", false
		}
	}
	// Server-to-server Supply calls carry no Origin; browsers must match the
	// endpoint allowlist exactly when one is configured.
	if origin := r.Header.Get("Origin"); origin != "" && !snapshot.OriginAllowed(endpoint.AllowedOrigins, origin) {
		writeAPIError(w, http.StatusForbidden, "origin_not_allowed", "origin is not allowlisted", reqID)
		return "", "", false
	}
	if len(request.Cur) > 0 && !currencyAllowed(request.Cur, placement.Currency) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "requested currency is not supported", reqID)
		return "", "", false
	}
	return siteDomain, sitePage, true
}
func (s *Server) runSupplyAuction(w http.ResponseWriter, r *http.Request, manifest *snapshot.Manifest, placement snapshot.Placement, request supplyRequest, bid auction.Request, reqID string) {
	auctionID, err := domain.NewUUIDv7()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "unable to create auction", reqID)
		return
	}
	bid.AuctionID = auctionID
	if bid.ContextBid != nil {
		bid.SiteDomain, bid.SitePage = "", ""
	}
	if request.TMax > 0 {
		bid.TMax = min(bid.TMax, time.Duration(request.TMax)*time.Millisecond)
	}
	started := time.Now()
	outcome := s.engine.Run(r.Context(), manifest, bid)
	ad, err := s.finalizeAuction(r, manifest, placement, outcome)
	if outcome.Filled {
		telemetry.Payload(r.Context(), "render.prepare", map[string]any{
			"request_id": reqID, "auction_id": auctionID, "creative_id": outcome.Winner.CreativeID,
			"media_type": placement.MediaType, "prepared": err == nil,
		})
	}
	if !outcome.Filled {
		writeJSON(w, http.StatusOK, map[string]any{"id": request.ID, "nbr": 2})
		s.logAuction(r.Context(), reqID, auctionID, placement.ID, "no_fill", started)
		return
	}
	if err != nil {
		s.logger.Error("failed to mint supply render tokens", slog.String("request_id", reqID), slog.Any("error", err))
		writeJSON(w, http.StatusOK, map[string]any{"id": request.ID, "nbr": 2})
		return
	}
	writeSupplyBid(w, request.ID, placement, outcome, ad)
	s.logAuction(r.Context(), reqID, auctionID, placement.ID, "filled", started)
}
func writeSupplyBid(w http.ResponseWriter, id string, placement snapshot.Placement, outcome auction.Outcome, ad adTokens) {
	adm := fmt.Sprintf("<iframe src=\"%s\" width=\"%d\" height=\"%d\" frameborder=\"0\" scrolling=\"no\" sandbox=\"allow-scripts allow-popups allow-popups-to-escape-sandbox\"></iframe>",
		htmlEscape(ad.RenderURL), placement.Width, placement.Height)
	if placement.MediaType == "video" {
		adm = outcome.Winner.VAST
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":    id,
		"cur":   placement.Currency,
		"bidid": outcome.Winner.BidID,
		"seatbid": []map[string]any{{
			"bid": []map[string]any{{
				"id": outcome.Winner.BidID, "impid": "1", "price": json.Number(auction.FormatCPMMicros(outcome.Winner.CPMMicros)),
				"crid": outcome.Winner.CreativeID, "cid": outcome.Winner.CampaignID,
				"w": placement.Width, "h": placement.Height, "adm": adm,
				// The Supply endpoint reports the impression server-to-server with
				// this token; it shares the event key with the SDK audience.
				"ext": map[string]any{"openads": map[string]any{
					"impression_url": ad.SupplyImpressionURL,
					"event_token":    ad.SupplyEventToken,
				}},
			}},
		}},
	})
}

type adRequest struct {
	RequestID   string `json:"request_id"`
	PlacementID string `json:"placement_id"`
	Slot        struct {
		ID     string `json:"id"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"slot"`
	Page struct {
		Origin string `json:"origin"`
		Path   string `json:"path"`
	} `json:"page"`
	Consent struct {
		Source string `json:"source"`
		Value  string `json:"value"`
	} `json:"consent"`
}

func (s *Server) handleAdRequests(w http.ResponseWriter, r *http.Request) {
	reqID := observability.RequestIDFromContext(r.Context())
	if r.Method == http.MethodOptions {
		origin := r.Header.Get("Origin")
		if origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Request-ID")
		w.Header().Set("Access-Control-Max-Age", "60")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "invalid_request", "method not allowed", reqID)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	manifest, _, err := snapshot.Current()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "config_unavailable", "no published SSP configuration", reqID)
		return
	}
	var request adRequest
	if !decodeJSON(w, r, &request, 64<<10) {
		return
	}
	telemetry.Payload(r.Context(), "sdk.request", map[string]any{
		"request_id": request.RequestID, "placement_id": request.PlacementID,
		"slot_id": request.Slot.ID, "width": request.Slot.Width, "height": request.Slot.Height,
		"consent_present": request.Consent.Value != "",
	})
	if domain.ValidateUUID32(request.RequestID) == nil {
		reqID = request.RequestID
		w.Header().Set("X-Request-ID", reqID)
	}
	placement, ok := s.sdkPlacement(w, r, manifest, request, reqID)
	if !ok {
		return
	}
	s.runSDKAuction(w, r, manifest, placement, request, reqID)
}

func (s *Server) sdkPlacement(w http.ResponseWriter, r *http.Request, manifest *snapshot.Manifest, request adRequest, reqID string) (snapshot.Placement, bool) {
	if request.PlacementID == "" || request.Slot.Width <= 0 || request.Slot.Height <= 0 {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "placement and slot are required", reqID)
		return snapshot.Placement{}, false
	}
	placement, ok := manifest.Supports(request.PlacementID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "placement_not_found", "placement is not active", reqID)
		return snapshot.Placement{}, false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = request.Page.Origin
	}
	if !snapshot.OriginAllowed(placement.AllowedOrigins, origin) {
		writeAPIError(w, http.StatusForbidden, "origin_not_allowed", "origin is not allowlisted", reqID)
		return snapshot.Placement{}, false
	}
	if request.Slot.Width != placement.Width || request.Slot.Height != placement.Height {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "slot size does not match the placement", reqID)
		return snapshot.Placement{}, false
	}
	if s.cfg.ClientRateLimit > 0 && !s.limiter.AllowContext(r.Context(), "client:"+placement.ID, s.cfg.ClientRateLimit) {
		w.Header().Set("Retry-After", "1")
		writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "client request rate exceeded", reqID)
		return snapshot.Placement{}, false
	}
	responseOrigin := origin
	if responseOrigin != "" {
		w.Header().Set("Access-Control-Allow-Origin", responseOrigin)
		w.Header().Set("Vary", "Origin")
	}
	return placement, true
}

func (s *Server) runSDKAuction(w http.ResponseWriter, r *http.Request, manifest *snapshot.Manifest, placement snapshot.Placement, request adRequest, reqID string) {
	telemetry.RegisterBrowserTrace(r.Context())
	started := time.Now()
	audienceCtx, finishAudience := telemetry.Stage(r.Context(), "business", "ssp.audience.resolve")
	segments, resolveErr := s.resolveAudience(audienceCtx, reqID, placement, request)
	telemetry.Payload(audienceCtx, "audience.result", map[string]any{
		"privacy_policy": placement.PrivacyPolicy, "segment_count": len(segments), "failed": resolveErr != nil,
	})
	finishAudience()
	if resolveErr != nil {
		s.logger.Warn("audience resolve failed; failing closed", slog.String("request_id", reqID), slog.Any("error", resolveErr))
		writeNoFill(w, reqID, "audience_unavailable")
		s.logAuction(r.Context(), reqID, "", placement.ID, "no_fill_audience", started)
		return
	}
	auctionID, err := domain.NewUUIDv7()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "internal_error", "unable to create auction", reqID)
		return
	}
	budget := s.cfg.AuctionTimeout
	outcome := s.engine.Run(r.Context(), manifest, auction.Request{
		MediaType: placement.MediaType, VideoMinSeconds: 1, VideoMaxSeconds: 120,
		AuctionID: auctionID, PlacementID: placement.ID, SiteDomain: normalizeDomain(request.Page.Origin),
		SitePage: request.Page.Origin + request.Page.Path, Width: placement.Width, Height: placement.Height,
		Currency: placement.Currency, FloorCPMMicros: placement.FloorCPMMicros, TMax: budget,
		Segments: segments,
	})
	ad, err := s.finalizeAuction(r, manifest, placement, outcome)
	telemetry.Payload(r.Context(), "sdk.result", map[string]any{
		"auction_id": auctionID, "filled": outcome.Filled, "creative_id": outcome.Winner.CreativeID,
		"media_type": placement.MediaType, "finalize_failed": err != nil,
	})
	if !outcome.Filled {
		writeNoFill(w, reqID, "no_fill")
		s.logAuction(r.Context(), reqID, auctionID, placement.ID, "no_fill", started)
		return
	}
	if err != nil {
		s.logger.Error("failed to mint SDK render tokens", slog.String("request_id", reqID), slog.Any("error", err))
		writeNoFill(w, reqID, "token_error")
		return
	}
	writeSDKAd(w, reqID, auctionID, placement, outcome, ad, started)
	s.logAuction(r.Context(), reqID, auctionID, placement.ID, "filled", started)
}

func writeSDKAd(w http.ResponseWriter, reqID, auctionID string, placement snapshot.Placement, outcome auction.Outcome, ad adTokens, started time.Time) {
	if placement.MediaType == "video" {
		writeJSON(w, http.StatusOK, map[string]any{
			"request_id": reqID, "status": "filled",
			"ad": map[string]any{"creative_id": outcome.Winner.CreativeID, "format": "vast", "vast_xml": outcome.Winner.VAST,
				"event_token": ad.EventToken, "expires_at": ad.ExpiresAt},
			"diagnostics": map[string]any{"auction_id": auctionID, "outcome": "bid", "duration_ms": time.Since(started).Milliseconds()},
		})

		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"request_id": reqID,
		"status":     "filled",
		"ad": map[string]any{
			"creative_id": outcome.Winner.CreativeID,
			"format":      "image",
			"render_url":  ad.RenderURL,
			"click_url":   ad.ClickURL,
			"event_token": ad.EventToken,
			"expires_at":  ad.ExpiresAt,
		},
		"diagnostics": map[string]any{
			"auction_id":  auctionID,
			"outcome":     "bid",
			"duration_ms": time.Since(started).Milliseconds(),
		},
	})

}

type adTokens struct {
	RenderURL           string
	ClickURL            string
	EventToken          string
	SupplyImpressionURL string
	SupplyEventToken    string
	ExpiresAt           string
}

// finalizeAuction dispatches collected losses even when no ad can be returned.
func (s *Server) finalizeAuction(r *http.Request, manifest *snapshot.Manifest, placement snapshot.Placement, outcome auction.Outcome) (ad adTokens, err error) {
	if outcome.Filled {
		ad, err = s.mintAd(r, manifest, placement, outcome)
		if err != nil {
			// An uncertain registration cannot establish a loss.
			if s.registerMint != nil {
				return adTokens{}, err
			}
			outcome.RejectWinner()
		}
	}
	if len(outcome.Notices) > 0 {
		s.dispatchNotices(r.Context(), outcome)
	}
	return ad, err
}

func (s *Server) dispatchNotices(ctx context.Context, outcome auction.Outcome) {
	if len(outcome.Notices) == 0 {
		return
	}
	if s.noticeQueue == nil {
		go s.engine.Notify(context.WithoutCancel(ctx), outcome)
		return
	}
	items := make([]noticeoutbox.Item, 0, len(outcome.Notices))
	for _, notice := range outcome.Notices {
		items = append(items, noticeoutbox.Item{
			NoticeID: notice.NoticeID, EndpointID: notice.EndpointID, AuctionID: outcome.AuctionID,
			BidID: notice.BidID, URLTemplate: notice.URL, Reason: notice.Reason,
			PriceMicros: notice.PriceMicros, ReplaySafe: notice.ReplaySafe,
			SigningSecret: notice.SigningSecretBytes(),
		})
	}
	// Persist before the response leaves the handler. The request context can
	// be canceled as soon as the write completes, so a short detached timeout
	// is intentional; if storage is unavailable, preserve the old best effort
	// path instead of silently dropping the notice.
	enqueueCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := s.noticeQueue.Enqueue(enqueueCtx, items, started.UTC()); err != nil {
		s.logger.Error("failed to persist DSP notices; using in-process fallback",
			"auction_id", outcome.AuctionID, "notice_count", len(items), "error_class", "enqueue",
			s.noticeQueue.EnqueueFailure(enqueueCtx, err, time.Since(started)))
		go s.engine.Notify(context.WithoutCancel(ctx), outcome)
	}
}

func (s *Server) mintAd(r *http.Request, manifest *snapshot.Manifest, placement snapshot.Placement, outcome auction.Outcome) (adTokens, error) {
	if s.codec == nil {
		return adTokens{}, errors.New("renderer token codec is not configured")
	}
	now := time.Now().UTC()
	expires := now.Add(s.cfg.RenderTokenTTL)
	eventExpires := now.Add(s.cfg.EventTokenTTL)
	winner := outcome.Winner
	billable, err := domain.CalculateBillableFromCPM(domain.Micros(winner.CPMMicros), 1)
	if err != nil || billable <= 0 {
		return adTokens{}, fmt.Errorf("compute billable amount: %w", err)
	}
	publisherID := ""
	if property, ok := manifest.Properties[placement.PropertyID]; ok {
		publisherID = property.PublisherID
	}
	claims := token.EventClaims{
		TenantID: s.cfg.AdminTenantID, PublisherID: publisherID, PropertyID: placement.PropertyID,
		PlacementID: placement.ID, AuctionID: outcome.AuctionID,
		BidID: winner.BidID, ImpID: winner.ImpID, CreativeID: winner.CreativeID,
		DSPEndpointID: winner.EndpointID, Reservation: winner.Reservation,
		BidCPMMicros: winner.CPMMicros, BillableMicros: int64(billable),
		Currency: winner.Currency, BURLTarget: winner.BURL,
		ExpiresAt: eventExpires,
	}
	eventToken, err := s.codec.Seal(token.AudienceEvent, claims)
	if err != nil {
		return adTokens{}, err
	}
	supplyToken, err := s.codec.Seal(token.AudienceSupplyEvent, claims)
	if err != nil {
		return adTokens{}, err
	}
	clickToken, err := s.sealClick(outcome, expires)
	if err != nil {
		return adTokens{}, err
	}
	frameAncestors := strings.Join(placement.AllowedOrigins, " ")
	renderToken, err := s.codec.Seal(token.AudienceRender, token.RenderClaims{
		TenantID: s.cfg.AdminTenantID, PlacementID: placement.ID, AuctionID: outcome.AuctionID,
		BidID: winner.BidID, ImpID: winner.ImpID, CreativeID: winner.CreativeID,
		DSPEndpointID: winner.EndpointID, AssetRef: winner.Creative.AssetRef,
		AssetSHA256: winner.Creative.AssetSHA256, MIMEType: winner.Creative.MIMEType,
		Width: winner.Creative.Width, Height: winner.Creative.Height, LandingURL: winner.Creative.LandingURL,
		FrameAncestor: frameAncestors, ClickToken: clickToken, EventToken: eventToken, ExpiresAt: expires,
	})
	if err != nil {
		return adTokens{}, err
	}
	if s.registerMint != nil {
		if err := s.registerMint(r.Context(), claims, eventToken); err != nil {
			return adTokens{}, err
		}
	}
	return mintURLs(s.requestOrigin(r), supplyToken, renderToken, clickToken, eventToken, expires), nil
}

func mintURLs(origin, supplyToken, renderToken, clickToken, eventToken string, expires time.Time) adTokens {
	return adTokens{
		SupplyImpressionURL: origin + "/internal/v1/supply/impressions",
		SupplyEventToken:    supplyToken,
		RenderURL:           origin + "/render/v1/" + renderToken,
		ClickURL:            origin + "/click/v1/" + clickToken,
		EventToken:          eventToken,
		ExpiresAt:           expires.Format(time.RFC3339),
	}
}

func (s *Server) sealClick(outcome auction.Outcome, expires time.Time) (string, error) {
	winner := outcome.Winner
	var clickRef [16]byte
	if _, err := rand.Read(clickRef[:]); err != nil {
		return "", err
	}
	return s.codec.Seal(token.AudienceClick, token.ClickClaims{
		TenantID: s.cfg.AdminTenantID, AuctionID: outcome.AuctionID, BidID: winner.BidID,
		ImpID: winner.ImpID, Ref: fmt.Sprintf("%x", clickRef), LandingURL: winner.Creative.LandingURL, ExpiresAt: expires,
	})
}

func (s *Server) resolveAudience(ctx context.Context, reqID string, placement snapshot.Placement, request adRequest) ([]dmp.Segment, error) {
	if placement.PrivacyPolicy == "no_identity" {
		return nil, nil
	}
	if strings.TrimSpace(request.Consent.Value) == "" {
		return nil, nil
	}
	if s.dmp == nil || !s.dmp.Enabled() {
		return nil, nil
	}
	segments, err := s.dmp.Resolve(ctx, reqID, request.Consent.Value, s.cfg.MaxSegments)
	if err != nil {
		return nil, err
	}
	s.metrics.ObserveAudienceResolve()
	return segments, nil
}

func (s *Server) handleImpression(w http.ResponseWriter, r *http.Request) {
	if s.tracker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "rejected"})
		return
	}
	s.tracker.Handle(w, r, token.AudienceEvent)
}

// handleSupplyImpression accepts the server-to-server Supply report. The Supply
// credential identifies the endpoint; the sealed token carries the same event
// key as the SDK audience, so both paths share one ledger transaction.
func (s *Server) handleSupplyImpression(w http.ResponseWriter, r *http.Request) {
	reqID := observability.RequestIDFromContext(r.Context())
	if s.tracker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "rejected"})
		return
	}
	manifest, _, err := snapshot.Current()
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "config_unavailable", "no published SSP configuration", reqID)
		return
	}
	s.publishedImpression(w, r, manifest, reqID)
}

func (s *Server) publishedImpression(w http.ResponseWriter, r *http.Request, manifest *snapshot.Manifest, reqID string) {
	credential := strings.TrimSpace(r.Header.Get("X-Supply-Key"))
	if credential == "" {
		credential = bearerToken(r)
	}
	endpoint, ok := manifest.SupplyByCredentialHash(snapshot.HashSHA256Hex(credential))
	if credential == "" || !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthenticated", "supply credential is required", reqID)
		return
	}
	if !s.supplyIPAllowed(r) {
		writeAPIError(w, http.StatusForbidden, "source_ip_not_allowed", "source IP is not allowlisted for Supply", reqID)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "invalid supply impression body", reqID)
		return
	}
	if !s.verifySupplySignature(w, r, endpoint, credential, body, reqID) {
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.tracker.Handle(w, r, token.AudienceSupplyEvent)
}

func (s *Server) handleRender(w http.ResponseWriter, r *http.Request) {
	if s.renderer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "renderer_unavailable"})
		return
	}
	s.renderer.Render(w, r, r.PathValue("token"))
}

func (s *Server) handleRenderAsset(w http.ResponseWriter, r *http.Request) {
	if s.renderer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "renderer_unavailable"})
		return
	}
	s.renderer.Asset(w, r, r.PathValue("token"))
}

func (s *Server) handleClick(w http.ResponseWriter, r *http.Request) {
	if s.renderer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "renderer_unavailable"})
		return
	}
	s.renderer.Click(w, r, r.PathValue("token"))
}

func (s *Server) logAuction(ctx context.Context, reqID, auctionID, placementID, outcome string, started time.Time) {
	level := slog.LevelInfo
	if outcome == "filled" && time.Since(started) < 50*time.Millisecond {
		level = slog.LevelDebug
	}
	s.logger.Log(ctx, level, "auction completed",
		slog.String("request_id", reqID),
		slog.String("auction_id", auctionID),
		slog.String("placement_id", placementID),
		slog.String("outcome", outcome),
		slog.Int64("duration_ms", time.Since(started).Milliseconds()),
	)
}

// Start runs the HTTP server.
func (s *Server) Start() error {
	s.logger.Info("starting HTTP server", slog.String("addr", s.server.Addr))
	if err := securehttp.Serve(s.server); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen and serve: %w", err)
	}
	return nil
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error {
	s.logger.Info("shutting down HTTP server")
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

func (s *Server) ingressDeadlineMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/openrtb2/") && !strings.HasPrefix(r.URL.Path, "/sdk/v1/ad-requests") {
			next.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.AuctionTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(rw, r)
		s.logger.Log(r.Context(), securehttp.AccessLevel(r.URL.Path, rw.statusCode, time.Since(start)), "http request",
			slog.String("method", r.Method),
			slog.String("route", safeRoute(r.URL.Path)),
			slog.Int("status", rw.statusCode),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("request_id", observability.RequestIDFromContext(r.Context())),
		)
		s.metrics.Observe(rw.statusCode, time.Since(start))
	})
}

func (s *Server) recoveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func(ctx context.Context) {
			if rec := recover(); rec != nil {
				reqID := observability.RequestIDFromContext(ctx)
				s.logger.ErrorContext(ctx, "panic recovered", slog.Any("recover", rec), slog.String("request_id", reqID))
				writeJSON(w, http.StatusInternalServerError, map[string]string{
					"code": "internal_error", "message": "An unexpected error occurred.", "request_id": reqID,
				})
			}
		}(r.Context())
		next.ServeHTTP(w, r)
	})
}

// safeRoute keeps opaque bearer tokens out of access logs.
func safeRoute(path string) string {
	switch {
	case strings.HasPrefix(path, "/render/v1/assets/"):
		return "/render/v1/assets/{token}"
	case strings.HasPrefix(path, "/render/v1/"):
		return "/render/v1/{token}"
	case strings.HasPrefix(path, "/click/v1/"):
		return "/click/v1/{token}"
	default:
		return path
	}
}

func (s *Server) requestOrigin(r *http.Request) string {
	if s.cfg.PublicBaseURL != "" {
		return s.cfg.PublicBaseURL
	}
	if r.Host == "" {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if proto := r.Header.Get("X-Forwarded-Proto"); proto == "https" || proto == "http" {
		scheme = proto
	}
	return scheme + "://" + r.Host
}

// verifySupplySignature enforces the Supply v1 HMAC contract when enabled (or
// whenever the caller presents any signature header). The credential itself is
// the per-endpoint signing secret, so it is never echoed in errors or logs.
func (s *Server) verifySupplySignature(w http.ResponseWriter, r *http.Request, endpoint snapshot.SupplyEndpoint, credential string, body []byte, reqID string) bool {
	presented := requestauth.HasAnySignature(r)
	if !presented && !s.cfg.RequireSupplySignature {
		return true
	}
	if !presented {
		writeAPIError(w, http.StatusUnauthorized, "signature_required", "supply request signature is required", reqID)
		return false
	}
	nonce, err := requestauth.Verify(r, body, []byte(credential), time.Now().UTC(), s.cfg.RequestSignatureTTL)
	if err != nil {
		code := "invalid_signature"
		if errors.Is(err, requestauth.ErrTimestamp) {
			code = "signature_expired"
		}
		writeAPIError(w, http.StatusUnauthorized, code, "supply request signature is missing, invalid or expired", reqID)
		return false
	}
	if !s.consumeSupplyNonce(r.Context(), endpoint.ID, nonce, time.Now().UTC()) {
		writeAPIError(w, http.StatusUnauthorized, "signature_replayed", "supply request nonce was already used", reqID)
		return false
	}
	return true
}

func (s *Server) consumeSupplyNonce(ctx context.Context, endpointID, nonce string, now time.Time) bool {
	return s.consumeNonce(ctx, "supply", endpointID, nonce, now)
}

// ConsumePartnerNonce records a DSP partner signed-request nonce in the same
// shared replay ledger as Supply requests, under a separate scope.
func (s *Server) ConsumePartnerNonce(ctx context.Context, endpointID, nonce string, now time.Time) bool {
	return s.consumeNonce(ctx, "partner", endpointID, nonce, now)
}

func (s *Server) consumeNonce(ctx context.Context, scope, endpointID, nonce string, now time.Time) bool {
	if ttl := s.cfg.RequestSignatureTTL; s.sharedValkey != nil && ttl > 0 {
		callCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		value, err := s.sharedValkey.Do(callCtx, "SET", "ssp:nonce:"+scope+":"+endpointID+":"+nonce, "1", "NX", "PX", strconv.FormatInt(ttl.Milliseconds(), 10))
		cancel()
		if err == nil {
			return value == "OK"
		}
		s.logger.Warn("shared nonce store unavailable; falling back to in-process replay check", slog.Any("error", err))
	}
	s.nonceMu.Lock()
	defer s.nonceMu.Unlock()
	if s.nonces == nil {
		s.nonces = make(map[string]time.Time)
	}
	key := scope + "\x00" + endpointID + "\x00" + nonce
	if expires, ok := s.nonces[key]; ok && now.Before(expires) {
		return false
	}
	if len(s.nonces) > 4096 {
		for candidate, expires := range s.nonces {
			if !now.Before(expires) {
				delete(s.nonces, candidate)
			}
		}
	}
	s.nonces[key] = now.Add(s.cfg.RequestSignatureTTL)
	return true
}

func (s *Server) supplyIPAllowed(r *http.Request) bool {
	if len(s.cfg.SupplyAllowedCIDRs) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, network := range s.cfg.SupplyAllowedCIDRs {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func bearerToken(r *http.Request) string {
	authorization := r.Header.Get("Authorization")
	if strings.HasPrefix(authorization, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
	}
	return ""
}

func normalizeDomain(value string) string {
	value = strings.TrimSpace(value)
	if parsed, err := url.Parse(value); err == nil && parsed.Hostname() != "" {
		value = parsed.Hostname()
	}
	return strings.TrimSuffix(strings.ToLower(value), ".")
}

func currencyAllowed(values []string, expected string) bool {
	for _, value := range values {
		if strings.EqualFold(strings.TrimSpace(value), expected) {
			return true
		}
	}
	return false
}

func htmlEscape(value string) string {
	replacer := strings.NewReplacer("&", "&amp;", "\"", "&quot;", "'", "&#39;", "<", "&lt;", ">", "&gt;")
	return replacer.Replace(value)
}

func writeNoFill(w http.ResponseWriter, reqID, outcome string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"request_id":  reqID,
		"status":      "no_fill",
		"diagnostics": map[string]any{"outcome": outcome},
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, target any, limit int64) bool {
	reqID := observability.RequestIDFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	defer closeRequestBody(r.Body)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "invalid request body", reqID)
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "request body must contain one JSON value", reqID)
		return false
	}
	return true
}

func writeAPIError(w http.ResponseWriter, status int, code, message, reqID string) {
	payload := map[string]string{"code": code, "message": message}
	if reqID != "" {
		payload["request_id"] = reqID
	}
	writeJSON(w, status, payload)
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
		slog.Debug("SSP response write failed", "error", err)
	}
}

func closeRequestBody(body io.Closer) {
	if err := body.Close(); err != nil {
		slog.Debug("SSP request body close failed", "error", err)
	}
}
