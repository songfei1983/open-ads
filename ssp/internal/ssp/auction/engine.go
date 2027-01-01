// Package auction orchestrates the SSP fan-out, bid validation and first-price
// winner selection. It is transport neutral apart from the OpenRTB wire types.
package auction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/audience"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/dmp"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/limiter"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/netguard"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

// OpenRTB loss reason codes used by the sandbox profile.
const (
	LossBelowFloor         = 100
	LossExchangeFilter     = 101
	LossHigherBid          = 102
	LossOpportunityExpired = 2
)

const (
	maxBidResponseBytes = 1 << 20
	minRenderBudget     = time.Millisecond
)

// Request is the transport-neutral auction input.
type Request struct {
	pinnedImp        string
	pinnedSeat       string
	ContextBid       *ContextBid
	MediaType        string
	VideoMinSeconds  int
	VideoMaxSeconds  int
	AuctionID        string
	PlacementID      string
	SupplyEndpointID string
	SiteDomain       string
	SitePage         string
	Width            int
	Height           int
	Currency         string
	FloorCPMMicros   int64
	TMax             time.Duration
	Segments         []dmp.Segment
	// User, Device and Regs carry OpenRTB privacy/identity context verbatim.
	// They are forwarded only to endpoints whose bid URL is allowlisted by the
	// operator; see the external DSP onboarding contract.
	User, Device, Regs json.RawMessage
}

// Bid is a validated candidate.
type Bid struct {
	NoticeReplaySafe bool
	EndpointID       string
	EndpointName     string
	Priority         int
	BidID            string
	ImpID            string
	CampaignID       string
	CreativeID       string
	CPMMicros        int64
	Currency         string
	Reservation      string
	BURL             string
	NURL             string
	LURL             string
	Creative         snapshot.Creative
	VAST             string

	signingSecret string
}

// Notice is one deferred win or loss callback.
type Notice struct {
	ReplaySafe  bool
	URL         string
	Reason      int
	PriceMicros int64
	NoticeID    string
	EndpointID  string
	BidID       string

	signingSecret string
}

// Outcome is the complete auction result.
type Outcome struct {
	AuctionID  string
	Filled     bool
	Winner     Bid
	Losers     []Bid
	Rejections []string
	Duration   time.Duration
	Notices    []Notice
}

// RejectWinner replaces the tentative win with an exchange loss when the SSP
// cannot issue an ad. The winner's callback URLs passed validateResponse.
func (o *Outcome) RejectWinner() {
	if !o.Filled {
		return
	}
	winner := o.Winner
	o.Filled = false
	o.Winner = Bid{}
	o.Notices = slices.DeleteFunc(o.Notices, func(n Notice) bool { return n.Reason == 0 })
	if winner.LURL != "" {
		o.Notices = append(o.Notices, Notice{URL: winner.LURL, ReplaySafe: winner.NoticeReplaySafe,
			Reason: LossExchangeFilter, PriceMicros: winner.CPMMicros, EndpointID: winner.EndpointID, BidID: winner.BidID,
			NoticeID:      noticeID(o.AuctionID, winner.EndpointID, winner.BidID, LossExchangeFilter),
			signingSecret: winner.signingSecret})
	}
}

// Engine runs auctions against a manifest.
type Engine struct {
	AudienceKey, AudienceTenant, AudienceURL string
	ClientTLS                                *tls.Config
	Client                                   *http.Client
	NoticeClient                             *http.Client
	NoticeTimeout                            time.Duration
	Metrics                                  *observability.Metrics
	Logger                                   *slog.Logger
	Now                                      func() time.Time
	// AllowPrivateTargets disables the private-address guard on outbound
	// DSP/DMP traffic. Sandbox deployments set it because every service lives
	// on a private Docker network; it must stay false when the callback
	// allowlist can point at internal infrastructure.
	AllowPrivateTargets bool
	// Outbound v1 request signing. Empty values keep the headers off for
	// backwards-compatible local sandboxes.
	BidSigningSecret    []byte
	NoticeSigningSecret []byte
	breaker             *dspCircuitBreaker
	bidderLimiter       *limiter.Limiter
}

// Option customises engine construction.
type Option func(*Engine)

// AllowPrivateTargets lets the engine dial loopback and private addresses.
func AllowPrivateTargets() Option {
	return func(e *Engine) { e.AllowPrivateTargets = true }
}

// WithClientTLS installs the workload credentials on bid and notice clients.
func WithClientTLS(cfg *tls.Config) Option { return func(e *Engine) { e.ClientTLS = cfg } }

// WithDSPCircuitBreaker opens one endpoint's circuit after threshold consecutive
// bidder failures (transport error or timeout) and keeps it open for cooldown.
func WithDSPCircuitBreaker(threshold int, cooldown time.Duration) Option {
	return func(e *Engine) { e.breaker = newDSPCircuitBreaker(threshold, cooldown) }
}

// WithBidderQPSLimiter shares the server token-bucket limiter (and its optional
// Valkey backend) across all outbound DSP bid calls.
func WithBidderQPSLimiter(l *limiter.Limiter) Option {
	return func(e *Engine) {
		if l != nil {
			e.bidderLimiter = l
		}
	}
}

// NewEngine builds an engine with bounded, non-redirecting HTTP clients.
func NewEngine(metrics *observability.Metrics, logger *slog.Logger, options ...Option) *Engine {
	if logger == nil {
		logger = slog.Default()
	}
	engine := &Engine{
		Metrics:       metrics,
		Logger:        logger,
		NoticeTimeout: 300 * time.Millisecond,
		Now:           func() time.Time { return time.Now().UTC() },
		bidderLimiter: limiter.New(),
	}
	for _, option := range options {
		option(engine)
	}
	dial := netguard.DialContext(5*time.Second, engine.AllowPrivateTargets)
	transport := &http.Transport{
		TLSClientConfig:     engine.ClientTLS,
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
		DialContext:         dial,
	}
	noRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	guardedTransport := securehttp.HTTPSOnly(transport, engine.ClientTLS != nil)
	engine.Client = &http.Client{Transport: guardedTransport, CheckRedirect: noRedirect}
	engine.NoticeClient = &http.Client{
		Transport:     guardedTransport,
		Timeout:       500 * time.Millisecond,
		CheckRedirect: noRedirect,
	}
	return engine
}

// ContextBid binds a restricted serializer to one authorized endpoint.
type ContextBid struct {
	Endpoint, URL, Seat string
	Encode              func(string, int, int) ([]byte, error)
}
type wireRequest struct {
	ID     string          `json:"id"`
	AT     int             `json:"at"`
	TMax   int             `json:"tmax,omitempty"`
	Cur    []string        `json:"cur,omitempty"`
	Imp    []wireImp       `json:"imp"`
	Site   *wireSite       `json:"site,omitempty"`
	User   json.RawMessage `json:"user,omitempty"`
	Device json.RawMessage `json:"device,omitempty"`
	Regs   json.RawMessage `json:"regs,omitempty"`
}

type wireImp struct {
	ID       string      `json:"id"`
	TagID    string      `json:"tagid,omitempty"`
	BidFloor json.Number `json:"bidfloor,omitempty"`
	Currency string      `json:"bidfloorcur,omitempty"`
	Banner   *wireBanner `json:"banner,omitempty"`
	Video    *wireVideo  `json:"video,omitempty"`
}

type wireVideo struct {
	W           int      `json:"w"`
	H           int      `json:"h"`
	MIMEs       []string `json:"mimes"`
	MinDuration int      `json:"minduration"`
	MaxDuration int      `json:"maxduration"`
	Protocols   []int    `json:"protocols"`
}

type wireBanner struct {
	W int `json:"w"`
	H int `json:"h"`
}

type wireSite struct {
	Domain string `json:"domain,omitempty"`
	Page   string `json:"page,omitempty"`
}

type wireSegment struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type wireResponse struct {
	ID      string        `json:"id"`
	Cur     string        `json:"cur"`
	SeatBid []wireSeatBid `json:"seatbid"`
}

type wireSeatBid struct {
	Bid []wireBid `json:"bid"`
}

type wireBid struct {
	ID    string      `json:"id"`
	ImpID string      `json:"impid"`
	Price json.Number `json:"price"`
	AdID  string      `json:"adid,omitempty"`
	CID   string      `json:"cid,omitempty"`
	Crid  string      `json:"crid"`
	W     int         `json:"w,omitempty"`
	H     int         `json:"h,omitempty"`
	AdM   string      `json:"adm,omitempty"`
	NURL  string      `json:"nurl,omitempty"`
	LURL  string      `json:"lurl,omitempty"`
	BURL  string      `json:"burl,omitempty"`
	Ext   struct {
		ReservationRef   string      `json:"reservation_ref"`
		NoticeReplaySafe bool        `json:"notice_replay_safe"`
		OpenADS          *openADSExt `json:"openads"`
	} `json:"ext"`
}

type openADSExt struct {
	AssetRef      string `json:"asset_ref"`
	AssetSHA256   string `json:"asset_sha256"`
	AssetWidthPX  int    `json:"asset_width_px"`
	AssetHeightPX int    `json:"asset_height_px"`
	LandingURL    string `json:"landing_url"`
}

type bidderResult struct {
	endpoint snapshot.DSPEndpoint
	response wireResponse
	err      error
	outcome  string
}

// Run fans out to every active bidder and selects one winner.
func (e *Engine) Run(ctx context.Context, manifest *snapshot.Manifest, request Request) Outcome {
	ctx, finish := telemetry.Stage(ctx, "business", "ssp.auction")
	defer finish()
	started := e.now()
	outcome := Outcome{AuctionID: request.AuctionID}
	defer summarizeAuction(ctx, &outcome)
	// Duration is observed after the returned Outcome has been copied.
	defer func() {
		outcome.Duration = e.now().Sub(started)
		if e.Metrics != nil {
			e.Metrics.ObserveAuctionDuration(outcome.Duration)
		}
	}()
	noFill := func(reason string) Outcome {
		if reason != "" {
			outcome.Rejections = append(outcome.Rejections, reason)
		}
		e.observeAuction("no_fill")
		return outcome
	}
	if manifest == nil {
		return noFill("no_snapshot")
	}
	placement, ok := manifest.Supports(request.PlacementID)
	if !ok {
		return noFill("placement_not_active")
	}
	endpoints := manifest.ActiveDSPEndpoints()
	if len(endpoints) == 0 {
		return noFill("no_dsp_endpoints")
	}
	budget := request.TMax
	if budget <= 0 {
		budget = 50 * time.Millisecond
	}
	deadline := started.Add(budget)
	results, err := e.requestBids(ctx, endpoints, request, deadline)
	if err != nil {
		return noFill("request_encode_failed")
	}
	candidates := e.collectBids(ctx, results, request, placement, deadline, &outcome)
	if len(candidates) == 0 {
		return noFill("")
	}
	outcome.rank(ctx, candidates)
	e.observeAuction("filled")
	return outcome
}

func summarizeAuction(ctx context.Context, outcome *Outcome) {
	telemetry.Summary(ctx, attribute.Bool("auction.filled", outcome.Filled),
		attribute.Int("auction.loser_count", len(outcome.Losers)),
		attribute.Int("auction.rejection_count", len(outcome.Rejections)))
	telemetry.Payload(ctx, "auction.result", map[string]any{
		"filled": outcome.Filled, "winner_bid_id": outcome.Winner.BidID,
		"winner_endpoint_id": outcome.Winner.EndpointID, "winner_cpm_micros": outcome.Winner.CPMMicros,
		"loser_count": len(outcome.Losers), "rejections": outcome.Rejections,
	})
}

func encodeBidRequest(request Request, restrictAudience bool) (body, contextual []byte, err error) {
	if c := request.ContextBid; c != nil {
		b, e := c.Encode(request.AuctionID, request.Width, request.Height)
		return b, b, e
	}
	wire := buildWireRequest(request)
	body, err = json.Marshal(wire)
	if err != nil {
		return nil, nil, err
	}
	if !restrictAudience || wire.User == nil {
		return body, body, nil
	}
	// Only the configured audience bidder may receive user data.
	wire.User = nil
	contextual, err = json.Marshal(wire)
	return body, contextual, err
}

func (e *Engine) requestBids(ctx context.Context, endpoints []snapshot.DSPEndpoint, request Request, deadline time.Time) (<-chan bidderResult, error) {
	body, contextual, err := encodeBidRequest(request, e.AudienceKey != "")
	if err != nil {
		return nil, err
	}
	// One buffered slot per bidder lets all calls finish before validation.
	results := make(chan bidderResult, len(endpoints))
	var wg sync.WaitGroup
	for _, endpoint := range endpoints {
		if c := request.ContextBid; c != nil && (c.Endpoint != endpoint.ID || c.URL != endpoint.BidURL) {
			continue
		}
		wg.Add(1)
		go func(endpoint snapshot.DSPEndpoint) {
			defer wg.Done()
			payload := contextual
			if endpoint.BidURL == e.AudienceURL {
				payload = body
			}
			results <- e.callBidder(ctx, endpoint, payload, request, deadline)
		}(endpoint)
	}
	wg.Wait()
	close(results)
	return results, nil
}

func (e *Engine) collectBids(ctx context.Context, results <-chan bidderResult, request Request, placement snapshot.Placement, deadline time.Time, outcome *Outcome) []Bid {
	var candidates []Bid
	for result := range results {
		if result.err != nil {
			e.observeBidderFailure(result.outcome)
			outcome.Rejections = append(outcome.Rejections, "dsp_"+result.outcome)
			continue
		}
		e.observeDSPCall("ok")
		validationCtx, finishValidation := telemetry.Stage(ctx, "business", "ssp.bid.validate")
		valid, notices, rejected := e.validateResponse(result.endpoint, request, placement, result.response, deadline)
		telemetry.Summary(validationCtx, attribute.String("dsp.endpoint_id", result.endpoint.ID),
			attribute.Int("bid.valid_count", len(valid)), attribute.Int("bid.rejected_count", len(rejected)))
		telemetry.Payload(validationCtx, "validation.result", map[string]any{"rejections": rejected, "valid_count": len(valid)})
		finishValidation()
		candidates = append(candidates, valid...)
		outcome.Notices = append(outcome.Notices, notices...)
		outcome.Rejections = append(outcome.Rejections, rejected...)
	}
	return candidates
}

func (e *Engine) observeBidderFailure(reason string) {
	if reason != "qps_limited" {
		e.observeDSPCall(reason)
		return
	}
	if e.Metrics != nil {
		e.Metrics.ObserveDSPQPSLimited()
	}
}

func (outcome *Outcome) rank(ctx context.Context, candidates []Bid) {
	_, finishRank := telemetry.Stage(ctx, "business", "ssp.bid.rank")
	sortCandidates(candidates, outcome.AuctionID)
	finishRank()
	outcome.Winner = candidates[0]
	outcome.Losers = candidates[1:]
	for _, loser := range outcome.Losers {
		if loser.LURL != "" {
			outcome.Notices = append(outcome.Notices, Notice{URL: loser.LURL, ReplaySafe: loser.NoticeReplaySafe, Reason: LossHigherBid,
				PriceMicros: loser.CPMMicros, EndpointID: loser.EndpointID, BidID: loser.BidID, NoticeID: noticeID(outcome.AuctionID, loser.EndpointID, loser.BidID, LossHigherBid),
				signingSecret: loser.signingSecret})
		}
	}
	if outcome.Winner.NURL != "" {
		outcome.Notices = append(outcome.Notices, Notice{URL: outcome.Winner.NURL, ReplaySafe: outcome.Winner.NoticeReplaySafe, Reason: 0,
			PriceMicros: outcome.Winner.CPMMicros, EndpointID: outcome.Winner.EndpointID, BidID: outcome.Winner.BidID, NoticeID: noticeID(outcome.AuctionID, outcome.Winner.EndpointID, outcome.Winner.BidID, 0),
			signingSecret: outcome.Winner.signingSecret})
	}
	outcome.Filled = true
}

func (e *Engine) callBidder(ctx context.Context, endpoint snapshot.DSPEndpoint, body []byte, request Request, deadline time.Time) (result bidderResult) {
	ctx, finish := telemetry.Stage(ctx, "business", "ssp.dsp.exchange")
	defer finish()
	telemetry.Summary(ctx, attribute.String("dsp.endpoint_id", endpoint.ID))
	if e.bidderLimiter != nil && endpoint.QPSLimit > 0 &&
		!e.bidderLimiter.AllowContext(ctx, "dsp-bid:"+endpoint.ID, endpoint.QPSLimit) {
		return bidderResult{endpoint: endpoint, err: errors.New("dsp bid qps limit exceeded"), outcome: "qps_limited"}
	}
	if e.breaker != nil {
		if !e.breaker.allow(endpoint.ID, e.now()) {
			return bidderResult{endpoint: endpoint, err: errors.New("dsp circuit open"), outcome: "circuit_open"}
		}
		defer func() { e.breaker.record(endpoint.ID, result.outcome, e.now()) }()
	}
	if telemetry.PayloadEnabled() {
		var wire wireRequest
		if json.Unmarshal(body, &wire) == nil {
			telemetry.Payload(ctx, "openrtb.request", map[string]any{
				"id": wire.ID, "at": wire.AT, "tmax": wire.TMax, "cur": wire.Cur,
				"imp": wire.Imp, "site": map[string]any{"domain": request.SiteDomain},
				"audience_present": wire.User != nil,
			})
		}
	}
	defer func() {
		telemetry.Summary(ctx, attribute.String("dsp.outcome", result.outcome))
	}()
	return e.exchangeBid(ctx, endpoint, body, request, deadline)
}

func (e *Engine) exchangeBid(ctx context.Context, endpoint snapshot.DSPEndpoint, body []byte, request Request, deadline time.Time) (result bidderResult) {
	// Keep an absolute cutoff even if this goroutine stalls before installing
	// its timer. A parent deadline can be earlier than the auction deadline.
	started := time.Now()
	if parent, ok := ctx.Deadline(); ok && parent.Before(deadline) {
		deadline = parent
	}
	if limit := time.Duration(endpoint.TimeoutMS) * time.Millisecond; limit > 0 && started.Add(limit).Before(deadline) {
		deadline = started.Add(limit)
	}
	endpointBudget := deadline.Sub(started)
	if endpointBudget < minRenderBudget {
		return bidderResult{endpoint: endpoint, err: context.DeadlineExceeded, outcome: "timeout"}
	}
	callCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var connected, written, firstByte atomic.Int64
	var reused atomic.Bool
	callCtx = httptrace.WithClientTrace(callCtx, &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			connected.Store(time.Since(started).Nanoseconds())
			reused.Store(info.Reused)
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { written.Store(time.Since(started).Nanoseconds()) },
		GotFirstResponseByte: func() { firstByte.Store(time.Since(started).Nanoseconds()) },
	})
	defer func() {
		if result.outcome == "timeout" && e.Logger != nil {
			// Raw transport errors may embed the full URL; only emit timings and IDs.
			e.Logger.WarnContext(ctx, "DSP bid timed out", slog.String("request_id", request.AuctionID),
				slog.String("endpoint_id", endpoint.ID), slog.Duration("budget", endpointBudget),
				slog.Duration("elapsed", time.Since(started)), slog.Bool("connection_reused", reused.Load()),
				slog.Int64("connected_ns", connected.Load()), slog.Int64("written_ns", written.Load()),
				slog.Int64("first_byte_ns", firstByte.Load()))
		}
	}()
	return e.requestBid(ctx, callCtx, endpoint, body, request)
}

func (e *Engine) requestBid(ctx, callCtx context.Context, endpoint snapshot.DSPEndpoint, body []byte, request Request) bidderResult {
	httpRequest, err := http.NewRequestWithContext(callCtx, http.MethodPost, endpoint.BidURL, bytes.NewReader(body))
	if err != nil {
		return bidderResult{endpoint: endpoint, err: err, outcome: "error"}
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	httpRequest.Header.Set("Accept", "application/json")
	if len(request.Segments) > 0 && endpoint.BidURL == e.AudienceURL {
		if sig := audience.Sign(e.AudienceKey, e.AudienceTenant, body, time.Now()); sig != "" {
			httpRequest.Header.Set(audience.Header, sig)
		}
	}
	if c := request.ContextBid; c != nil {
		httpRequest.Header.Set(requestauth.HeaderSeatID, c.Seat)
	} else if request.pinnedSeat != "" {
		httpRequest.Header.Set(requestauth.HeaderSeatID, request.pinnedSeat)
	}
	httpRequest.Header.Set("X-Request-ID", request.AuctionID)
	// Include time spent dialing and transmitting the request in the bidder budget.
	if until, ok := callCtx.Deadline(); ok {
		// Do not send a bid that cannot fit even the minimum DSP response margin.
		if time.Until(time.UnixMilli(until.UnixMilli())) <= 2*time.Millisecond {
			return bidderResult{endpoint: endpoint, err: context.DeadlineExceeded, outcome: "timeout"}
		}
		httpRequest.Header.Set(securehttp.BidDeadlineHeader, strconv.FormatInt(until.UnixMilli(), 10))
	}
	bidSecret := e.BidSigningSecret
	if endpoint.SigningSecret != "" {
		bidSecret = []byte(endpoint.SigningSecret)
	}
	if len(bidSecret) > 0 {
		if err := requestauth.SignRequest(httpRequest, body, bidSecret, e.now()); err != nil {
			return bidderResult{endpoint: endpoint, err: fmt.Errorf("sign bid request: %w", err), outcome: "error"}
		}
	}
	return e.readBid(ctx, callCtx, endpoint, httpRequest)
}

func (e *Engine) readBid(ctx, callCtx context.Context, endpoint snapshot.DSPEndpoint, httpRequest *http.Request) bidderResult {
	client := e.Client
	if client == nil {
		client = http.DefaultClient
	}
	response, err := telemetry.Do(client, httpRequest, "ssp.dsp.bid")
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return bidderResult{endpoint: endpoint, err: err, outcome: "timeout"}
		}
		return bidderResult{endpoint: endpoint, err: err, outcome: "error"}
	}
	defer closeBidBody(response.Body)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return bidderResult{endpoint: endpoint, err: fmt.Errorf("dsp status %d", response.StatusCode), outcome: "error"}
	}
	// Reading the bounded body to EOF preserves HTTP/1.1 keep-alive for
	// chunked JSON; Decode alone may stop before the final chunk and trailer.
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxBidResponseBytes+1))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return bidderResult{endpoint: endpoint, err: err, outcome: "timeout"}
		}
		return bidderResult{endpoint: endpoint, err: err, outcome: "error"}
	}
	if len(payload) > maxBidResponseBytes {
		return bidderResult{endpoint: endpoint, err: fmt.Errorf("bid response exceeds size limit"), outcome: "error"}
	}
	var decoded wireResponse
	// The bounded body is already complete; avoid a second streaming buffer.
	// Typed json.Number fields retain decimal precision and Unmarshal rejects tails.
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return bidderResult{endpoint: endpoint, err: err, outcome: "error"}
	}
	traceBidResponse(ctx, decoded)
	return bidderResult{endpoint: endpoint, response: decoded, outcome: "ok"}
}

func traceBidResponse(ctx context.Context, decoded wireResponse) {
	if telemetry.PayloadEnabled() {
		bids := make([]map[string]any, 0)
		for _, seat := range decoded.SeatBid {
			for _, bid := range seat.Bid {
				if len(bids) >= 16 {
					break
				}
				bids = append(bids, map[string]any{"id": bid.ID, "impid": bid.ImpID,
					"price": bid.Price, "cid": bid.CID, "crid": bid.Crid, "w": bid.W, "h": bid.H})
			}
		}
		telemetry.Payload(ctx, "openrtb.response", map[string]any{"id": decoded.ID, "cur": decoded.Cur, "bids": bids})
	}

}

func (e *Engine) validateResponse(endpoint snapshot.DSPEndpoint, request Request, placement snapshot.Placement, response wireResponse, deadline time.Time) ([]Bid, []Notice, []string) {
	if response.ID != request.AuctionID {
		e.observeBidRejected("invalid_response")
		return nil, nil, []string{"bid_response_id_mismatch"}
	}
	currency := strings.ToUpper(strings.TrimSpace(response.Cur))
	if currency == "" {
		currency = placement.Currency
	}
	var valid []Bid
	var notices []Notice
	var rejected []string
	for _, seat := range response.SeatBid {
		for _, wire := range seat.Bid {
			bid := Bid{EndpointID: endpoint.ID, EndpointName: endpoint.Name, Priority: endpoint.Priority,
				BidID: wire.ID, ImpID: wire.ImpID, signingSecret: endpoint.SigningSecret,
				CampaignID: wire.CID, CreativeID: wire.Crid, Currency: currency, Reservation: wire.Ext.ReservationRef, NoticeReplaySafe: wire.Ext.NoticeReplaySafe && wire.Ext.ReservationRef != "",
				BURL: wire.BURL, NURL: wire.NURL, LURL: wire.LURL}
			reject := func(reason string, lossCode int) {
				e.observeBidRejected(reason)
				rejected = append(rejected, reason)
				if wire.LURL != "" && endpoint.CallbackAllowed(wire.LURL) {
					notices = append(notices, Notice{URL: wire.LURL, ReplaySafe: bid.NoticeReplaySafe, Reason: lossCode, PriceMicros: bid.CPMMicros,
						EndpointID: endpoint.ID, BidID: wire.ID,
						NoticeID: noticeID(request.AuctionID, endpoint.ID, wire.ID, lossCode), signingSecret: bid.signingSecret})
				}
			}
			if reason, code := validateBid(&bid, wire, endpoint, placement, request, deadline); reason != "" {
				reject(reason, code)
				continue
			}
			valid = append(valid, bid)
		}
	}
	return valid, notices, rejected
}

func validateBid(bid *Bid, wire wireBid, endpoint snapshot.DSPEndpoint, placement snapshot.Placement, request Request, deadline time.Time) (string, int) {
	if wire.ImpID != request.impressionID() {
		return "invalid_response", LossExchangeFilter
	}
	if bid.Currency != placement.Currency {
		return "currency_mismatch", LossExchangeFilter
	}
	micros, err := ParseCPMMicros(wire.Price.String())
	if err != nil {
		return "invalid_response", LossExchangeFilter
	}
	bid.CPMMicros = micros
	if micros < placement.FloorCPMMicros {
		return "below_floor", LossBelowFloor
	}
	if wire.ID == "" || bid.Reservation == "" {
		return "invalid_response", LossExchangeFilter
	}
	return validateBidCreative(bid, wire, endpoint, placement, request.MediaType, deadline)
}

func validateBidCreative(bid *Bid, wire wireBid, endpoint snapshot.DSPEndpoint, placement snapshot.Placement, mediaType string, deadline time.Time) (string, int) {
	creative, ok := endpoint.ActiveCreative(wire.Crid)
	if !ok || !creativeMatches(wire, creative) {
		return "creative_not_whitelisted", LossExchangeFilter
	}
	if wire.W > 0 && (wire.W != placement.Width || wire.H != placement.Height) {
		return "creative_not_whitelisted", LossExchangeFilter
	}
	if wire.W == 0 && (creative.Width != placement.Width || creative.Height != placement.Height) {
		return "creative_not_whitelisted", LossExchangeFilter
	}
	if !callbackURLsAllowed(endpoint, wire) {
		return "creative_not_whitelisted", LossExchangeFilter
	}
	if time.Until(deadline) < minRenderBudget {
		return "deadline_expired", LossOpportunityExpired
	}
	if !checkVideoMarkup(bid, wire, creative, mediaType) {
		return "invalid_response", LossExchangeFilter
	}
	bid.Creative = creative
	return "", 0
}

func checkVideoMarkup(bid *Bid, wire wireBid, creative snapshot.Creative, mediaType string) bool {
	if mediaType == "video" {
		if creative.MIMEType != "video/mp4" || wire.AdM == "" || fmt.Sprintf("%x", sha256.Sum256([]byte(wire.AdM))) != creative.AssetSHA256 {
			return false
		}
		bid.VAST = wire.AdM
	} else if creative.MIMEType == "video/mp4" {
		return false
	}
	return true
}

func creativeMatches(wire wireBid, creative snapshot.Creative) bool {
	ext := wire.Ext.OpenADS
	if ext == nil {
		return false
	}
	if !strings.EqualFold(ext.AssetRef, creative.AssetRef) || !strings.EqualFold(ext.AssetSHA256, creative.AssetSHA256) {
		return false
	}
	if ext.AssetWidthPX != creative.Width || ext.AssetHeightPX != creative.Height {
		return false
	}
	if !strings.EqualFold(ext.LandingURL, creative.LandingURL) {
		return false
	}
	if _, ok := snapshot.SupportedMIME(creative.MIMEType); !ok {
		return false
	}
	return true
}

func callbackURLsAllowed(endpoint snapshot.DSPEndpoint, bid wireBid) bool {
	for _, raw := range []string{bid.NURL, bid.LURL, bid.BURL} {
		if raw == "" {
			continue
		}
		if !endpoint.CallbackAllowed(raw) {
			return false
		}
	}
	return true
}

func sortCandidates(candidates []Bid, auctionID string) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.CPMMicros != b.CPMMicros {
			return a.CPMMicros > b.CPMMicros
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		hashA, hashB := tieHash(auctionID, a.EndpointID), tieHash(auctionID, b.EndpointID)
		if hashA != hashB {
			return hashA < hashB
		}
		return a.EndpointID < b.EndpointID
	})
}

func tieHash(auctionID, endpointID string) string {
	digest := sha256.Sum256([]byte(auctionID + "|" + endpointID))
	return hex.EncodeToString(digest[:])
}

func noticeID(auctionID, endpointID, bidID string, outcome int) string {
	hash := sha256.New()
	for _, part := range []string{"openads.notice.v1", auctionID, endpointID, bidID, fmt.Sprintf("%d", outcome)} {
		hash.Write(strconv.AppendInt(nil, int64(len(part)), 10))
		hash.Write([]byte{':'})
		hash.Write([]byte(part))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (r Request) impressionID() string {
	if r.pinnedImp != "" {
		return r.pinnedImp
	}
	return "1"
}

func buildWireRequest(request Request) wireRequest {
	wire := wireRequest{
		ID:   request.AuctionID,
		AT:   1,
		TMax: int(request.TMax / time.Millisecond),
		Cur:  []string{request.Currency},
		Imp: []wireImp{{
			ID:       request.impressionID(),
			TagID:    request.PlacementID,
			BidFloor: json.Number(FormatCPMMicros(request.FloorCPMMicros)),
			Currency: request.Currency,
		}},
	}
	if request.MediaType == "video" {
		wire.Imp[0].Video = &wireVideo{
			W: request.Width, H: request.Height, MIMEs: []string{"video/mp4"},
			MinDuration: request.VideoMinSeconds, MaxDuration: request.VideoMaxSeconds,
			Protocols: []int{13}, // VAST 4.2
		}
	} else {
		wire.Imp[0].Banner = &wireBanner{W: request.Width, H: request.Height}
	}
	if request.SiteDomain != "" || request.SitePage != "" {
		wire.Site = &wireSite{Domain: request.SiteDomain, Page: request.SitePage}
	}
	wire.User = wireUser(request)
	if len(request.Device) > 0 {
		wire.Device = request.Device
	}
	if len(request.Regs) > 0 {
		wire.Regs = request.Regs
	}
	return wire
}

func wireUser(request Request) json.RawMessage {
	if len(request.Segments) > 0 {
		segments, user := userSegments(request)
		if encoded, err := json.Marshal([]map[string]any{{"id": "openads-dmp", "segment": segments}}); err == nil {
			user["data"] = encoded
		}
		if encoded, err := json.Marshal(user); err == nil {
			return encoded
		}
	} else if len(request.User) > 0 {
		return request.User
	}
	return nil
}

func userSegments(request Request) ([]wireSegment, map[string]json.RawMessage) {
	segments := make([]wireSegment, 0, len(request.Segments))
	for _, segment := range request.Segments {
		segments = append(segments, wireSegment{ID: segment.ID, Name: segment.Name})
	}
	user := map[string]json.RawMessage{}
	if len(request.User) > 0 {
		if err := json.Unmarshal(request.User, &user); err != nil {
			slog.Debug("decode optional user fields", "error", err)
		}
		if user == nil {
			user = map[string]json.RawMessage{}
		}
	}
	return segments, user
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now().UTC()
}

func (e *Engine) observeAuction(outcome string) {
	if e.Metrics != nil {
		e.Metrics.ObserveAuction(outcome)
	}
}

func (e *Engine) observeDSPCall(outcome string) {
	if e.Metrics != nil {
		e.Metrics.ObserveDSPCall(outcome)
	}
}

func (e *Engine) observeBidRejected(reason string) {
	if e.Metrics != nil {
		e.Metrics.ObserveBidRejected(reason)
	}
}

func closeBidBody(body io.Closer) {
	if err := body.Close(); err != nil {
		slog.Debug("close bidder response", "error", err)
	}
}
