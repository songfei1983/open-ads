package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

// PartnerSecretLookup resolves the signing secret of one DSP endpoint. The
// secret is also the per-endpoint Supply HMAC credential: no separate static
// API key is introduced for the partner creative API.
type PartnerSecretLookup func(endpointID string) (string, bool)

// PartnerNonceConsumer atomically records a signed-request nonce. It returns
// false when the nonce was already used and the request must be rejected.
type PartnerNonceConsumer func(ctx context.Context, endpointID, nonce string, now time.Time) bool

// PartnerEndpointLookup resolves the published policy of one DSP endpoint.
// The partner API only knows DSP endpoints by their opaque UUID.
type PartnerEndpointLookup func(endpointID string) (snapshot.DSPEndpoint, bool)

// PartnerRateLimiter is the shared limiter surface used by the partner API.
// *limiter.Limiter implements it; a nil limiter disables QPS gating.
type PartnerRateLimiter interface {
	AllowContext(ctx context.Context, key string, rate int) bool
}

// PartnerHandlerConfig configures the DSP partner self-service creative API.
type PartnerHandlerConfig struct {
	Store          ManagementStore
	Uploader       CreativeAssetUploader
	TenantHex      string
	SignatureTTL   time.Duration
	Logger         *slog.Logger
	LookupSecret   PartnerSecretLookup
	LookupEndpoint PartnerEndpointLookup
	Limiter        PartnerRateLimiter
	ConsumeNonce   PartnerNonceConsumer
	// Now is injectable for tests. Production leaves it nil to use time.Now.
	Now func() time.Time
}

type partnerHandler struct {
	store          ManagementStore
	uploader       CreativeAssetUploader
	tenantHex      string
	signatureTTL   time.Duration
	logger         *slog.Logger
	lookupSecret   PartnerSecretLookup
	lookupEndpoint PartnerEndpointLookup
	limiter        PartnerRateLimiter
	consumeNonce   PartnerNonceConsumer
	now            func() time.Time
}

// NewPartnerHandler builds the authenticated DSP creative self-service API.
// Every request is signed with the DSP endpoint's signing secret; the endpoint
// ID in the path scopes both reads and writes to that credential.
func NewPartnerHandler(config PartnerHandlerConfig) http.Handler {
	logger := config.Logger
	if logger == nil {
		logger = slog.Default()
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	return &partnerHandler{
		store: config.Store, uploader: config.Uploader, tenantHex: config.TenantHex,
		signatureTTL: config.SignatureTTL, logger: logger, lookupSecret: config.LookupSecret,
		lookupEndpoint: config.LookupEndpoint, limiter: config.Limiter,
		consumeNonce: config.ConsumeNonce, now: now,
	}
}

func (h *partnerHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	segments := splitPath(strings.TrimPrefix(r.URL.Path, "/partner/v1"))
	if len(segments) != 3 || segments[0] != "dsp-endpoints" || snapshot.ValidateID(segments[1]) != nil {
		writeAPIError(w, http.StatusNotFound, CodeNotFound, "resource not found")
		return
	}
	endpointID, resource := segments[1], segments[2]
	switch resource {
	case "creative-assets":
		if r.Method != http.MethodPost {
			writeAPIError(w, http.StatusMethodNotAllowed, CodeInvalidRequest, "method not allowed")
			return
		}
	case "creative-registry":
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			writeAPIError(w, http.StatusMethodNotAllowed, CodeInvalidRequest, "method not allowed")
			return
		}
	default:
		writeAPIError(w, http.StatusNotFound, CodeNotFound, "resource not found")
		return
	}

	body, ok := readPartnerBody(w, r, resource)
	if !ok {
		return
	}
	if !h.authorize(w, r, endpointID, body) {
		return
	}
	switch resource {
	case "creative-assets":
		h.uploadAsset(w, r, body)
	case "creative-registry":
		if r.Method == http.MethodGet {
			h.listCreativeRegistry(w, r, endpointID)
			return
		}
		h.upsertCreativeRegistry(w, r, endpointID, body)
	}
}

func readPartnerBody(w http.ResponseWriter, r *http.Request, resource string) ([]byte, bool) {
	limit := int64(1 << 20)
	if resource == "creative-assets" {
		limit = render.MaxUploadBytes
	}
	if r.ContentLength > limit {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the size limit")
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, CodeInvalidRequest, "request body could not be read")
		return nil, false
	}
	if int64(len(body)) > limit {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds the size limit")
		return nil, false
	}
	return body, true
}

func (h *partnerHandler) authorize(w http.ResponseWriter, r *http.Request, endpointID string, body []byte) bool {
	if h.lookupSecret == nil {
		writeAPIError(w, http.StatusServiceUnavailable, CodeInternal, "partner creative API is not configured")
		return false
	}
	secret, ok := h.lookupSecret(endpointID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, CodeNotFound, "resource not found")
		return false
	}
	if secret == "" {
		writeAPIError(w, http.StatusForbidden, "signing_secret_not_configured", "this DSP endpoint has no signing secret")
		return false
	}
	if h.lookupEndpoint != nil {
		endpoint, ok := h.lookupEndpoint(endpointID)
		if !ok {
			writeAPIError(w, http.StatusNotFound, CodeNotFound, "resource not found")
			return false
		}
		if !partnerIPAllowed(r, endpoint.PartnerAllowedCIDRs) {
			writeAPIError(w, http.StatusForbidden, "source_ip_not_allowed", "source IP is not allowlisted for this DSP partner")
			return false
		}
		if endpoint.PartnerQPSLimit > 0 && h.limiter != nil &&
			!h.limiter.AllowContext(r.Context(), "partner-api:"+endpointID, endpoint.PartnerQPSLimit) {
			w.Header().Set("Retry-After", "1")
			writeAPIError(w, http.StatusTooManyRequests, "partner_rate_limited", "DSP partner API QPS limit exceeded")
			return false
		}
	}
	if !requestauth.HasAnySignature(r) {
		writeAPIError(w, http.StatusUnauthorized, "signature_required", "partner request signature is required")
		return false
	}
	now := h.now().UTC()
	nonce, err := requestauth.Verify(r, body, []byte(secret), now, h.signatureTTL)
	if err != nil {
		code := "invalid_signature"
		if errors.Is(err, requestauth.ErrTimestamp) {
			code = "signature_expired"
		}
		writeAPIError(w, http.StatusUnauthorized, code, "partner request signature is missing, invalid or expired")
		return false
	}
	if h.consumeNonce == nil || !h.consumeNonce(r.Context(), endpointID, nonce, now) {
		writeAPIError(w, http.StatusUnauthorized, "signature_replayed", "partner request nonce was already used")
		return false
	}
	return true
}

func partnerIPAllowed(r *http.Request, cidrs []string) bool {
	if len(cidrs) == 0 {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	for _, raw := range cidrs {
		_, network, err := net.ParseCIDR(strings.TrimSpace(raw))
		if err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

func (h *partnerHandler) uploadAsset(w http.ResponseWriter, r *http.Request, body []byte) {
	if h.uploader == nil || h.tenantHex == "" {
		writeAPIError(w, http.StatusServiceUnavailable, CodeInternal, "creative asset upload is not configured")
		return
	}
	result, err := h.uploader.Upload(h.tenantHex, body)
	if err != nil {
		switch {
		case errors.Is(err, render.ErrUploadTooLarge):
			writeAPIError(w, http.StatusRequestEntityTooLarge, "asset_too_large", "creative exceeds the maximum asset size")
		case errors.Is(err, render.ErrUploadUnsupported):
			writeAPIError(w, http.StatusUnsupportedMediaType, CodeUnsupportedCreative, "only PNG and JPEG images are accepted by this upload endpoint")
		case errors.Is(err, render.ErrUploadInvalid):
			writeAPIError(w, http.StatusUnprocessableEntity, CodeInvalidRequest, "image dimensions must be between 1 and 4096 pixels")
		case errors.Is(err, render.ErrAssetTampered):
			writeAPIError(w, http.StatusConflict, "asset_conflict", "an existing asset with this digest failed integrity verification")
		default:
			h.logger.Error("partner creative asset upload failed", slog.Any("error", err))
			writeAPIError(w, http.StatusInternalServerError, CodeInternal, "creative asset could not be stored")
		}
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (h *partnerHandler) upsertCreativeRegistry(w http.ResponseWriter, r *http.Request, endpointID string, body []byte) {
	var request CreativeRegistryUpsert
	if err := decodePartnerJSON(body, &request); err != nil {
		writeAPIError(w, http.StatusBadRequest, CodeInvalidRequest, "request body is invalid")
		return
	}
	valid := make([]CreativeRegistration, 0, len(request.Creatives))
	rejected := make([]CreativeRegistryRejection, 0)
	for i := range request.Creatives {
		entry := request.Creatives[i]
		if err := ValidateCreativeRegistration(&entry); err != nil {
			rejected = append(rejected, CreativeRegistryRejection{CreativeID: entry.CreativeID, Reason: err.Error()})
			continue
		}
		valid = append(valid, entry)
	}
	accepted, err := h.store.UpsertCreativeRegistry(r.Context(), endpointID, valid)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, CreativeRegistryResult{AcceptedCount: accepted, Rejected: rejected})
}

func (h *partnerHandler) listCreativeRegistry(w http.ResponseWriter, r *http.Request, endpointID string) {
	response, err := h.store.ListCreativeWhitelist(r.Context(), endpointID)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func decodePartnerJSON(body []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("request body must contain one JSON value")
	}
	return nil
}

func (h *partnerHandler) writeStoreError(w http.ResponseWriter, err error) {
	var apiErr *apiError
	switch {
	case errors.As(err, &apiErr):
		writeAPIError(w, apiErr.status, apiErr.code, apiErr.message)
	case errors.Is(err, ErrVersionConflict):
		writeAPIError(w, http.StatusConflict, CodeVersionConflict, "resource version does not match")
	case errors.Is(err, ErrNotFound):
		writeAPIError(w, http.StatusNotFound, CodeNotFound, "resource not found")
	case errors.Is(err, ErrInvalidReference):
		writeAPIError(w, http.StatusUnprocessableEntity, CodeInvalidReference, "referenced resource is not published")
	case errors.Is(err, ErrRegistryNotReady):
		writeAPIError(w, http.StatusUnprocessableEntity, CodeBusinessRule, "publish the DSP endpoint before syncing its creative registry")
	default:
		h.logger.Error("SSP partner creative request failed", slog.Any("error", err))
		writeAPIError(w, http.StatusInternalServerError, CodeInternal, "internal error")
	}
}
