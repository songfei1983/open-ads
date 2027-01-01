package render

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/songfei1983/open-ads/identity/telemetry"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

// Impressions records one authenticated impression. *ledger.Store implements it.
type Impressions interface {
	RecordImpression(ctx context.Context, imp ledger.Impression) (ledger.ImpressionResult, error)
}

// Tracker accepts token-authenticated impression signals and books them through
// the ledger. The browser SDK audience and the Supply audience share one ledger
// transaction, so a client-side and a server-side report for the same
// impression can never book twice.
type Tracker struct {
	Codec    *token.Codec
	TenantID string
	Store    Impressions
	Metrics  *observability.Metrics
}

type impressionRequest struct {
	Measure    json.RawMessage `json:"measure_viewability"`
	EventToken string          `json:"event_token"`
	EventID    string          `json:"event_id"`
	OccurredAt string          `json:"occurred_at"`
}

// Handle records one token-authenticated impression for the given audience.
func (t *Tracker) Handle(w http.ResponseWriter, r *http.Request, audience string) {
	t.handle(w, r, audience, func(context.Context) time.Time { return time.Now() }, nil)
}

type impressionBinding func(token.EventClaims, impressionRequest, time.Time) Impressions

func (t *Tracker) handle(w http.ResponseWriter, r *http.Request, audience string, clock func(context.Context) time.Time, bind impressionBinding) {
	ctx, finish := telemetry.Stage(r.Context(), "business", "ssp.impression.process")
	defer finish()

	var auctionID, creativeID, eventID string
	reason := "unavailable"
	respond := func(code int, status string) {
		telemetry.Payload(ctx, "impression.result", map[string]any{
			"auction_id": auctionID, "creative_id": creativeID, "event_id": eventID,
			"status": status, "reason": reason, "duplicate": status == "duplicate", "http_status": code,
		})
		t.Metrics.ObserveImpression(audience == token.AudienceSupplyEvent, code)
		writeImpression(w, code, status)
	}
	if t.Codec == nil || t.Store == nil {
		respond(http.StatusServiceUnavailable, "rejected")
		return
	}
	reason = "invalid_request"
	request, claims, now, verified := t.verifyEvent(ctx, audience, r.Body, clock)
	if !verified {
		respond(http.StatusBadRequest, "rejected")
		return
	}
	auctionID, creativeID = claims.AuctionID, claims.CreativeID
	reason = "invalid_amount"
	imp, ok := makeImpression(claims, request.OccurredAt, now)
	if !ok {
		respond(http.StatusBadRequest, "rejected")
		return
	}
	reason = "ledger_failed"
	store := t.Store
	if bind != nil {
		store = bind(claims, request, now)
		if store == nil {
			respond(http.StatusBadRequest, "rejected")
			return
		}
	}
	result, err := store.RecordImpression(ctx, imp)
	if err != nil {
		if errors.Is(err, ledger.ErrEntryNotFound) {
			respond(http.StatusBadRequest, "rejected")
			return
		}
		respond(http.StatusServiceUnavailable, "rejected")
		return
	}
	eventID = result.EventID
	reason = result.Status
	t.beginView(audience, request, result.Status)
	if result.Status == "duplicate" {
		respond(http.StatusOK, result.Status)
		return
	}
	respond(http.StatusAccepted, result.Status)
}

func (t *Tracker) verifyEvent(ctx context.Context, audience string, body io.Reader, clock func(context.Context) time.Time) (impressionRequest, token.EventClaims, time.Time, bool) {
	var request impressionRequest
	var claims token.EventClaims
	decoder := json.NewDecoder(io.LimitReader(body, 16<<10))
	if decoder.Decode(&request) != nil || request.EventToken == "" || t.Codec.Open(audience, request.EventToken, &claims) != nil {
		return request, claims, time.Time{}, false
	}
	now := clock(ctx).UTC()
	return request, claims, now, claims.TenantID == t.TenantID && !claims.Expired(now)
}

func (t *Tracker) beginView(audience string, request impressionRequest, status string) {
	if audience == token.AudienceEvent && string(request.Measure) == "true" && status == "accepted" && t.Metrics != nil {
		t.Metrics.Views.Begin(request.EventToken)
	}

}

func makeImpression(claims token.EventClaims, occurred string, now time.Time) (ledger.Impression, bool) {
	amount := claims.BillableMicros
	if amount <= 0 {
		computed, err := domain.CalculateBillableFromCPM(domain.Micros(claims.BidCPMMicros), 1)
		if err != nil || computed <= 0 {
			return ledger.Impression{}, false
		}
		amount = int64(computed)
	}
	occurredAt := now
	if occurred != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, occurred); err == nil {
			occurredAt = parsed.UTC()
		} else if parsed, err := time.Parse(time.RFC3339, occurred); err == nil {
			occurredAt = parsed.UTC()
		}
	}

	return ledger.Impression{
		AuctionID:      claims.AuctionID,
		BidID:          claims.BidID,
		ImpID:          claims.ImpID,
		PublisherID:    claims.PublisherID,
		PropertyID:     claims.PropertyID,
		PlacementID:    claims.PlacementID,
		DSPID:          claims.DSPEndpointID,
		CreativeID:     claims.CreativeID,
		Currency:       claims.Currency,
		AmountMicros:   domain.Micros(amount),
		OccurredAt:     occurredAt,
		ReservationRef: claims.Reservation,
		BURLTarget:     claims.BURLTarget,
	}, true

}

func writeImpression(w http.ResponseWriter, status int, outcome string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Access-Control-Allow-Origin", "null")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"status": outcome}); err != nil {
		slog.Debug("write impression response", "error", err)
	}
}

// HandleView accepts a single observation. It never calls the ledger.
func (t *Tracker) HandleView(w http.ResponseWriter, r *http.Request) {
	if t == nil || t.Codec == nil || t.Metrics == nil {
		writeImpression(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	var input struct {
		EventToken string `json:"event_token"`
		Visible    *bool  `json:"visible"`
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	var claims token.EventClaims
	if err != nil || json.Unmarshal(data, &input) != nil || input.Visible == nil ||
		t.Codec.Open(token.AudienceEvent, input.EventToken, &claims) != nil || claims.TenantID != t.TenantID || claims.Expired(time.Now()) {
		writeImpression(w, http.StatusBadRequest, "rejected")
		return
	}
	if !t.Metrics.Views.Finish(input.EventToken, *input.Visible) {
		writeImpression(w, http.StatusOK, "unmatched")
		return
	}
	writeImpression(w, http.StatusAccepted, "accepted")
}
