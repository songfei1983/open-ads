package decision

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

// VideoCatalog supplies video creatives for a bid request.
type VideoCatalog interface {
	VideoCreatives(context.Context) ([]domain.VideoCreative, error)
}

// FixtureDecisioner evaluates the published in-process manifest. It identifies
// eligible candidates and, when configured with a budget Reserver, atomically
// acquires a budget reservation and returns a valid bid response.
type FixtureDecisioner struct {
	Videos          VideoCatalog
	ManifestVersion string
	Whitelist       []domain.WhiteListEntry
	Reserver        lease.Reserver
	TokenCodec      *lease.TokenCodec
	BaseNoticeURL   string
	TenantID        string
	BudgetFallback  bool
}

func (f FixtureDecisioner) Decide(ctx context.Context, req Request) (result Response, resultErr error) {
	ctx, finish := telemetry.Stage(ctx, "business", "dsp.decision")
	defer finish()
	counts := recordDecisionRequest(ctx, req)
	defer func() { counts.recordResult(ctx, req, result, resultErr) }()
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	size, videos, err := f.media(ctx, req)
	if err != nil {
		return Response{}, err
	}
	if req.ImpressionCount != 1 || size.Width <= 0 || size.Height <= 0 {
		return noBid(req.ID), nil
	}
	input := decisionInput{req: req, size: size, videos: videos, domainName: normalizeDomain(req.SiteDomain), now: time.Now().UTC()}
	candidates, err := f.candidates(&input)
	if err != nil {
		return Response{}, err
	}
	return f.choose(ctx, &input, candidates, counts)
}

type decisionInput struct {
	req        Request
	size       domain.BannerSize
	videos     []domain.VideoCreative
	domainName string
	now        time.Time
}

// filterCounts is local to one decision and stays nil when payload tracing is off.
type filterCounts map[string]int

func recordDecisionRequest(ctx context.Context, req Request) filterCounts {
	if !telemetry.PayloadEnabled() {
		return nil
	}
	telemetry.Payload(ctx, "decision.request", map[string]any{
		"id": req.ID, "impression_count": req.ImpressionCount, "banner_width": req.BannerWidth,
		"banner_height": req.BannerHeight, "video": req.Video, "currencies": req.Currencies,
		"site_domain": req.SiteDomain, "segment_count": len(req.Segments),
	})
	return make(filterCounts)
}

func (counts filterCounts) add(reason string) {
	if counts != nil {
		counts[reason]++
	}
}

func (counts filterCounts) recordResult(ctx context.Context, req Request, result Response, resultErr error) {
	telemetry.Summary(ctx, attribute.Bool("decision.no_bid", result.NoBid),
		attribute.Bool("decision.video", req.Video != nil),
		attribute.Bool("decision.failed", resultErr != nil))
	telemetry.Payload(ctx, "decision.result", map[string]any{
		"no_bid": result.NoBid, "no_bid_reason": result.NoBidReason, "candidate": result.Candidate,
		"line_item_id": result.CandidateLineItemID, "bid_id": result.BidID,
		"creative_id": result.CreativeID, "campaign_id": result.CampaignID,
		"price": result.Price, "currency": result.Currency, "filters": map[string]int(counts), "failed": resultErr != nil,
	})
}

func (f FixtureDecisioner) media(ctx context.Context, req Request) (domain.BannerSize, []domain.VideoCreative, error) {
	if req.Video == nil {
		return domain.BannerSize{Width: req.BannerWidth, Height: req.BannerHeight}, nil, nil
	}
	if f.Videos == nil {
		return domain.BannerSize{}, nil, nil
	}
	size := domain.BannerSize{Width: req.Video.Width, Height: req.Video.Height}
	videos, err := f.Videos.VideoCreatives(ctx)
	return size, videos, err
}

func (f FixtureDecisioner) candidates(input *decisionInput) (iter.Seq[snapshot.Candidate], error) {
	candidates := snapshot.Recall(f.ManifestVersion, input.domainName, input.size, input.req.Segments)
	if input.req.Video == nil {
		return candidates, nil
	}
	var m *snapshot.Manifest
	var err error
	if f.ManifestVersion == "" {
		m, _, err = snapshot.LoadCurrent()
	} else {
		m, err = snapshot.Load(f.ManifestVersion)
	}
	if err != nil {
		return nil, err
	}
	items := make([]snapshot.Candidate, 0, len(m.LineItems))
	for _, line := range m.LineItems {
		items = append(items, snapshot.Candidate{Item: line, Campaign: m.Campaigns[line.CampaignID]})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Item.BidCPMMicros == items[j].Item.BidCPMMicros {
			return items[i].Item.ID < items[j].Item.ID
		}
		return items[i].Item.BidCPMMicros > items[j].Item.BidCPMMicros
	})

	return slices.Values(items), nil
}

func (f FixtureDecisioner) choose(ctx context.Context, input *decisionInput, candidates iter.Seq[snapshot.Candidate], counts filterCounts) (Response, error) {
	var rejected Response
	for recalled := range candidates {
		counts.add("recalled")
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		video, reason := f.eligible(input, &recalled)
		if reason != "" {
			counts.add(reason)
			continue
		}
		counts.add("eligible")
		failure := candidateNoBid(input.req.ID, &recalled.Item)
		if f.Reserver == nil {
			return failure, nil
		}
		res, risk, err := f.reserve(ctx, &recalled.Item, input.now, counts)
		if err == nil {
			counts.add("budget_reserved")
			return f.bid(input, &recalled, video, res, risk)
		}
		if !errors.Is(err, lease.ErrInsufficientBudget) {
			return failure, err
		}
		deadline, bounded := ctx.Deadline()
		// Try at most one more eligible line, and only on a definite rejection.
		if !f.BudgetFallback || rejected.Candidate || (bounded && time.Until(deadline) < 2*time.Millisecond) {
			return failure, nil
		}
		rejected = failure
	}
	if rejected.Candidate {
		return rejected, nil
	}
	return noBid(input.req.ID), nil
}

func candidateNoBid(requestID string, item *domain.LineItem) Response {
	response := noBid(requestID)
	response.Candidate = true
	response.CandidateLineItemID = item.ID
	response.CandidateBidCPMMicros = item.BidCPMMicros
	return response
}

func (f FixtureDecisioner) eligible(input *decisionInput, recalled *snapshot.Candidate) (*domain.VideoCreative, string) {
	req, now := &input.req, input.now
	lineItem, campaign := recalled.Item, recalled.Campaign
	if !campaign.Active || !withinSchedule(now, campaign.StartsAt, campaign.EndsAt) {
		return nil, "campaign_inactive_or_schedule"
	}
	lineItemStartsAt := time.Time{}
	if lineItem.StartsAt != nil {
		lineItemStartsAt = *lineItem.StartsAt
	}
	if !lineItem.Active || !withinSchedule(now, lineItemStartsAt, lineItem.EndsAt) || !currencyMatches(lineItem.Currency, req.Currencies) {
		return nil, "line_item_inactive_schedule_or_currency"
	}
	var video *domain.VideoCreative
	if req.Video != nil {
		video = f.matchingVideo(input, lineItem.ID)
		if video == nil {
			return nil, "video_creative_unavailable"
		}
		// Video dimensions are matched against the linked VAST creative.
		lineItem.BannerSizes = nil
		lineItem.BannerWidth = 0
		lineItem.BannerHeight = 0
	} else if !hasValidCreative(recalled.Creatives, lineItem, f.Whitelist) {
		return nil, "creative_unavailable"
	}
	if !matchesAudience(lineItem, req.Segments) {
		return nil, "audience_mismatch"
	}
	if !matchesTargeting(lineItem, input.domainName, req.SitePage, input.size.Width, input.size.Height) {
		return nil, "targeting_mismatch"
	}

	return video, ""
}

func (f FixtureDecisioner) matchingVideo(input *decisionInput, id string) *domain.VideoCreative {
	for i := range input.videos {
		v := &input.videos[i]
		if v.LineItemID != id || !MatchesVideo(input.req.Video, v.Width, v.Height, v.Duration, "video/mp4") {
			continue
		}
		if _, err := v.Metadata(f.TenantID); err == nil {
			return v
		}
	}
	return nil
}

func nextID(prefix string) string {
	id, err := domain.NewUUIDv7()
	if err != nil {
		// Preserve the original prefix-only fallback on UUID generation failure.
		return prefix
	}
	return prefix + id
}

func (f FixtureDecisioner) reserve(ctx context.Context, best *domain.LineItem, now time.Time, counts filterCounts) (lease.Reservation, domain.Micros, error) {
	spendRisk, err := domain.CalculateSpendFromCPM(domain.Micros(best.BidCPMMicros), 1)
	if err != nil || spendRisk <= 0 {
		spendRisk = 1
	}

	demands := budgetDemands(*best, spendRisk)

	resID := nextID("res-")
	reserveStarted := time.Now()
	reserveCtx, finishReserve := telemetry.Stage(ctx, "business", "dsp.budget.reserve")
	res, err := f.Reserver.ReserveForBid(reserveCtx, resID, demands, now)
	finishReserve()
	if err != nil {
		counts.add("budget_reservation_failed")
		// Safe fail-closed no-bid when budget is insufficient or unavailable.
		slog.WarnContext(ctx, "DSP budget reservation failed", slog.String("request_id", observability.RequestIDFromContext(ctx)),
			slog.String("line_item", best.ID),
			slog.Duration("budget_reserve_duration", time.Since(reserveStarted)), slog.Any("error", err))
	}
	return res, spendRisk, err
}

func (f FixtureDecisioner) creative(recalled *snapshot.Candidate, video *domain.VideoCreative) (string, domain.AssetMeta) {
	if video != nil {
		meta, err := video.Metadata(f.TenantID)
		if err != nil {
			return video.ID, domain.AssetMeta{}
		}
		return video.ID, meta
	}
	// Eligibility checks that at least one complete asset exists. Keep the
	// original delivery order and selection criteria after reservation.
	for _, id := range recalled.Item.CreativeIDs {
		c, ok := recalled.Creatives[id]
		if !ok || !c.Active || c.AssetMeta.Hash == "" || !supportedImageMIME(c.AssetMeta.MIMEType) {
			continue
		}
		if whitelisted(c.AssetMeta, f.Whitelist) {
			return id, c.AssetMeta
		}
	}
	return "", domain.AssetMeta{}
}

func (f FixtureDecisioner) token(input *decisionInput, best *domain.LineItem, bidID string, res lease.Reservation, spendRisk domain.Micros) string {
	tenantID := f.TenantID
	if tenantID == "" {
		tenantID = "00000000000000000000000000000001"
	}
	if f.TokenCodec == nil {
		return ""
	}
	claims := lease.ReservationClaims{
		TenantID:       tenantID,
		ReservationID:  res.ID,
		AuctionID:      input.req.ID,
		BidID:          bidID,
		ImpressionID:   "1",
		LineItemID:     best.ID,
		Currency:       best.Currency,
		ReservedMicros: int64(spendRisk),
		ExpiresAt:      input.now.Add(10 * time.Minute),
		Demands:        res.Demands,
		LeaseIDs:       res.LeaseIDs,
	}

	token, err := f.TokenCodec.Seal(claims)
	if err != nil {
		// Preserve the existing tokenless response on seal failure.
		return ""
	}
	return token
}

func noticeURLs(baseURL, bidID, token string) (string, string, string) {
	nurl := baseURL + "/rtb/v1/win/" + bidID + "?price=${AUCTION_PRICE}"
	burl := baseURL + "/rtb/v1/billable/" + bidID
	lurl := baseURL + "/rtb/v1/loss/" + bidID + "?reason=${AUCTION_LOSS}"
	if token != "" {
		// The win notice carries the reservation reference so the DSP can
		// persist non-billable win attribution without settling budget.
		nurl += "&ref=" + token
		lurl += "&ref=" + token
	}

	return nurl, burl, lurl
}

func (f FixtureDecisioner) bid(input *decisionInput, recalled *snapshot.Candidate, video *domain.VideoCreative, res lease.Reservation, risk domain.Micros) (Response, error) {
	bidID := nextID("bid-")
	best := &recalled.Item
	crid, asset := f.creative(recalled, video)
	if crid == "" {
		return noBid(input.req.ID), nil
	}
	token := f.token(input, best, bidID, res, risk)
	baseURL := f.BaseNoticeURL
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8081"
	}

	nurl, burl, lurl := noticeURLs(baseURL, bidID, token)
	width, height := input.size.Width, input.size.Height
	var adMarkup string
	if video != nil {
		document, err := video.Document()
		if err != nil {
			return Response{}, err
		}
		adMarkup = string(document)
	} else {
		adMarkup = fmt.Sprintf("<iframe src=\"%s/render/v1/%s\" width=\"%d\" height=\"%d\" frameborder=\"0\" scrolling=\"no\"></iframe>", baseURL, crid, width, height)
	}
	return Response{
		RequestID:             input.req.ID,
		NoBid:                 false,
		Candidate:             true,
		CandidateLineItemID:   best.ID,
		CandidateBidCPMMicros: best.BidCPMMicros,
		BidID:                 bidID,
		ImpressionID:          "1",
		Price:                 float64(best.BidCPMMicros) / 1_000_000.0,
		AdMarkup:              adMarkup,
		CreativeID:            crid,
		CampaignID:            best.CampaignID,
		Currency:              best.Currency,
		Width:                 width,
		Height:                height,
		ReservationID:         res.ID,
		ReservationToken:      token,
		WinNoticeURL:          nurl,
		BillableNoticeURL:     burl,
		LossNoticeURL:         lurl,
		AssetRef:              asset.AssetRef,
		AssetSHA256:           asset.Hash,
		AssetWidth:            asset.Width,
		AssetHeight:           asset.Height,
		LandingURL:            asset.LandingURL,
	}, nil
}

func budgetDemands(lineItem domain.LineItem, amount domain.Micros) []lease.Demand {
	scopes := lineItem.BudgetScopes
	if len(scopes) == 0 {
		scopes = []string{"daily", "lifetime"}
	}
	demands := make([]lease.Demand, 0, len(scopes))
	for _, scope := range scopes {
		demands = append(demands, lease.Demand{ScopeID: lineItem.ID + ":" + scope, AmountMicros: amount})
	}
	return demands
}

func currencyMatches(lineItemCurrency string, requestCurrencies []string) bool {
	if lineItemCurrency == "" {
		return true // In-memory fixtures predating currency-aware manifests.
	}
	for _, currency := range requestCurrencies {
		if currency == lineItemCurrency {
			return true
		}
	}
	return false
}

func withinSchedule(now, startsAt time.Time, endsAt *time.Time) bool {
	if !startsAt.IsZero() && now.Before(startsAt) {
		return false
	}
	return endsAt == nil || now.Before(*endsAt)
}

func matchesTargeting(item domain.LineItem, siteDomain, sitePage string, width, height int) bool {
	return matchesDomain(&item, siteDomain) && matchesPage(&item, sitePage) && matchesSize(&item, width, height)
}

func matchesDomain(item *domain.LineItem, host string) bool {
	if len(item.SiteDomains) == 0 {
		return item.SiteDomain == "" || normalizeDomain(item.SiteDomain) == host
	}
	for _, candidate := range item.SiteDomains {
		if normalizeDomain(candidate) == host {
			return true
		}
	}
	return false
}

func matchesPage(item *domain.LineItem, page string) bool {
	if len(item.PagePathPrefixes) == 0 {
		return item.SitePage == "" || item.SitePage == page
	}
	if parsed, err := url.Parse(page); err == nil && parsed.Scheme != "" {
		page = parsed.EscapedPath()
	}
	for _, prefix := range item.PagePathPrefixes {
		if strings.HasPrefix(page, prefix) {
			return true
		}
	}
	return false
}

func matchesSize(item *domain.LineItem, width, height int) bool {
	if len(item.BannerSizes) == 0 {
		return (item.BannerWidth <= 0 && item.BannerHeight <= 0) || (item.BannerWidth == width && item.BannerHeight == height)
	}
	for _, size := range item.BannerSizes {
		if size.Width == width && size.Height == height {
			return true
		}
	}
	return false
}

func hasValidCreative(creatives map[string]domain.Creative, lineItem domain.LineItem, whitelist []domain.WhiteListEntry) bool {
	for _, creativeID := range lineItem.CreativeIDs {
		creative, ok := creatives[creativeID]
		if !ok || !creative.Active {
			continue
		}
		asset := creative.AssetMeta
		if asset.SizeKB <= 0 || asset.Hash == "" || asset.AssetRef == "" || !supportedImageMIME(asset.MIMEType) {
			continue
		}
		if whitelisted(asset, whitelist) {
			return true
		}
	}
	return false
}

func whitelisted(asset domain.AssetMeta, whitelist []domain.WhiteListEntry) bool {
	for _, allowed := range whitelist {
		if allowed.Host == asset.Host && allowed.MIME == asset.MIMEType {
			return true
		}
	}
	return false
}

func supportedImageMIME(mime string) bool {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

func normalizeDomain(value string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
}

func noBid(requestID string) Response {
	return Response{RequestID: requestID, NoBid: true, NoBidReason: 2}
}

// NewFixtureDecisioner creates a fixture policy for a single known asset host.
func NewFixtureDecisioner(version string) FixtureDecisioner {
	return FixtureDecisioner{
		ManifestVersion: version,
		Whitelist:       []domain.WhiteListEntry{{Host: "example.com", MIME: "image/png"}},
	}
}

func matchesAudience(item domain.LineItem, segments map[string]bool) bool {
	if len(item.IncludeSegments)+len(item.ExcludeSegments) == 0 {
		return true
	}
	if len(segments) == 0 {
		return false
	}
	for _, id := range item.ExcludeSegments {
		if segments[id] {
			return false
		}
	}
	for _, id := range item.IncludeSegments {
		if segments[id] {
			return true
		}
	}
	return len(item.IncludeSegments) == 0
}
