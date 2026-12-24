package decision

import (
	"context"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"iter"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

// FixtureDecisioner evaluates the published in-process manifest. It identifies
// eligible candidates and, when configured with a budget Reserver, atomically
// acquires a budget reservation and returns a valid bid response.
type VideoCatalog interface {
	VideoCreatives(context.Context) ([]domain.VideoCreative, error)
}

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
	var counts map[string]int
	if telemetry.PayloadEnabled() {
		counts = make(map[string]int)
		telemetry.Payload(ctx, "decision.request", map[string]any{
			"id": req.ID, "impression_count": req.ImpressionCount, "banner_width": req.BannerWidth,
			"banner_height": req.BannerHeight, "video": req.Video, "currencies": req.Currencies,
			"site_domain": req.SiteDomain, "segment_count": len(req.Segments),
		})
	}
	count := func(reason string) {
		if counts != nil {
			counts[reason]++
		}
	}
	defer func() {
		telemetry.Summary(ctx, attribute.Bool("decision.no_bid", result.NoBid),
			attribute.Bool("decision.video", req.Video != nil),
			attribute.Bool("decision.failed", resultErr != nil))
		telemetry.Payload(ctx, "decision.result", map[string]any{
			"no_bid": result.NoBid, "no_bid_reason": result.NoBidReason, "candidate": result.Candidate,
			"line_item_id": result.CandidateLineItemID, "bid_id": result.BidID,
			"creative_id": result.CreativeID, "campaign_id": result.CampaignID,
			"price": result.Price, "currency": result.Currency, "filters": counts, "failed": resultErr != nil,
		})
	}()
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	size := domain.BannerSize{Width: req.BannerWidth, Height: req.BannerHeight}
	var videos []domain.VideoCreative
	if req.Video != nil {
		size = domain.BannerSize{Width: req.Video.Width, Height: req.Video.Height}
		if f.Videos == nil {
			return noBid(req.ID), nil
		}
		var err error
		videos, err = f.Videos.VideoCreatives(ctx)
		if err != nil {
			return Response{}, err
		}
	}
	if req.ImpressionCount != 1 || size.Width <= 0 || size.Height <= 0 {
		return noBid(req.ID), nil
	}
	domainName := normalizeDomain(req.SiteDomain)
	now := time.Now().UTC()
	var rejected Response
	candidates := snapshot.Recall(f.ManifestVersion, domainName, size, req.Segments)
	if req.Video != nil {
		var m *snapshot.Manifest
		var err error
		if f.ManifestVersion == "" {
			m, _, err = snapshot.LoadCurrent()
		} else {
			m, err = snapshot.Load(f.ManifestVersion)
		}
		if err != nil {
			return Response{}, err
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
		candidates = iter.Seq[snapshot.Candidate](func(yield func(snapshot.Candidate) bool) {
			for _, item := range items {
				if !yield(item) {
					return
				}
			}
		})
	}
	for recalled := range candidates {
		count("recalled")
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		lineItem, campaign := recalled.Item, recalled.Campaign
		if !campaign.Active || !withinSchedule(now, campaign.StartsAt, campaign.EndsAt) {
			count("campaign_inactive_or_schedule")
			continue
		}
		lineItemStartsAt := time.Time{}
		if lineItem.StartsAt != nil {
			lineItemStartsAt = *lineItem.StartsAt
		}
		if !lineItem.Active || !withinSchedule(now, lineItemStartsAt, lineItem.EndsAt) || !currencyMatches(lineItem.Currency, req.Currencies) {
			count("line_item_inactive_schedule_or_currency")
			continue
		}
		var video *domain.VideoCreative
		tw, th := size.Width, size.Height
		if req.Video != nil {
			for i := range videos {
				v := &videos[i]
				if v.LineItemID == lineItem.ID && MatchesVideo(req.Video, v.Width, v.Height, v.Duration, "video/mp4") {
					if _, err := v.Metadata(f.TenantID); err == nil {
						video = v
						break
					}
				}
			}
			if video == nil {
				count("video_creative_unavailable")
				continue
			}
			// Video dimensions are matched against the linked VAST creative.
			lineItem.BannerSizes = nil
			lineItem.BannerWidth = 0
			lineItem.BannerHeight = 0
		} else if !hasValidCreative(recalled.Creatives, lineItem, f.Whitelist) {
			count("creative_unavailable")
			continue
		}
		if !matchesAudience(lineItem, req.Segments) {
			count("audience_mismatch")
			continue
		}
		if !matchesTargeting(lineItem, domainName, req.SitePage, tw, th) {
			count("targeting_mismatch")
			continue
		}
		count("eligible")
		best := lineItem
		if f.Reserver == nil {
			// A valid bid remains forbidden until the budget reservation succeeds.
			return Response{RequestID: req.ID, NoBid: true, NoBidReason: 2, Candidate: true,
				CandidateLineItemID: best.ID, CandidateBidCPMMicros: best.BidCPMMicros}, nil
		}

		spendRisk, _ := domain.CalculateSpendFromCPM(domain.Micros(best.BidCPMMicros), 1)
		if spendRisk <= 0 {
			spendRisk = 1
		}

		demands := budgetDemands(best, spendRisk)

		resUUID, _ := domain.NewUUIDv7()
		resID := "res-" + resUUID
		reserveStarted := time.Now()
		reserveCtx, finishReserve := telemetry.Stage(ctx, "business", "dsp.budget.reserve")
		res, err := f.Reserver.ReserveForBid(reserveCtx, resID, demands, now)
		finishReserve()
		if err != nil {
			count("budget_reservation_failed")
			// Safe fail-closed no-bid when budget is insufficient or unavailable.
			slog.WarnContext(ctx, "DSP budget reservation failed", slog.String("request_id", observability.RequestIDFromContext(ctx)),
				slog.String("line_item", best.ID),
				slog.Duration("budget_reserve_duration", time.Since(reserveStarted)), slog.Any("error", err))
			failure := Response{RequestID: req.ID, NoBid: true, NoBidReason: 2, Candidate: true, CandidateLineItemID: best.ID, CandidateBidCPMMicros: best.BidCPMMicros}
			if !errors.Is(err, lease.ErrInsufficientBudget) {
				return failure, err
			}
			deadline, bounded := ctx.Deadline()
			if !f.BudgetFallback || rejected.Candidate || (bounded && time.Until(deadline) < 2*time.Millisecond) {
				return failure, nil
			}
			rejected = failure
			continue
		}
		count("budget_reserved")
		bidUUID, _ := domain.NewUUIDv7()
		bidID := "bid-" + bidUUID
		impID := "1"
		price := float64(best.BidCPMMicros) / 1_000_000.0
		crid := ""
		var chosen domain.Creative
		if video != nil {
			meta, _ := video.Metadata(f.TenantID)
			crid = video.ID
			chosen = domain.Creative{ID: crid, Active: true, AssetMeta: meta}
		} else {
			for _, creativeID := range best.CreativeIDs {
				candidate, ok := recalled.Creatives[creativeID]
				if !ok || !candidate.Active || candidate.AssetMeta.Hash == "" {
					continue
				}
				if !supportedImageMIME(candidate.AssetMeta.MIMEType) {
					continue
				}
				if !whitelisted(candidate.AssetMeta, f.Whitelist) {
					continue
				}
				crid, chosen = creativeID, candidate
				break
			}
		}
		if crid == "" {
			return noBid(req.ID), nil
		}
		tenantID := f.TenantID
		if tenantID == "" {
			tenantID = "00000000000000000000000000000001"
		}
		var token string
		if f.TokenCodec != nil {
			claims := lease.ReservationClaims{
				TenantID:       tenantID,
				ReservationID:  res.ID,
				AuctionID:      req.ID,
				BidID:          bidID,
				ImpressionID:   impID,
				LineItemID:     best.ID,
				Currency:       best.Currency,
				ReservedMicros: int64(spendRisk),
				ExpiresAt:      now.Add(10 * time.Minute),
				Demands:        res.Demands,
				LeaseIDs:       res.LeaseIDs,
			}
			token, _ = f.TokenCodec.Seal(claims)
		}
		baseURL := f.BaseNoticeURL
		if baseURL == "" {
			baseURL = "http://127.0.0.1:8081"
		}
		nurl := baseURL + "/rtb/v1/win/" + bidID + "?price=${AUCTION_PRICE}"
		burl := baseURL + "/rtb/v1/billable/" + bidID
		lurl := baseURL + "/rtb/v1/loss/" + bidID + "?reason=${AUCTION_LOSS}"
		if token != "" {
			// The win notice carries the reservation reference so the DSP can
			// persist non-billable win attribution without settling budget.
			nurl += "&ref=" + token
			lurl += "&ref=" + token
		}
		width, height := size.Width, size.Height
		if width <= 0 && len(best.BannerSizes) > 0 {
			width, height = best.BannerSizes[0].Width, best.BannerSizes[0].Height
		}
		adMarkup := fmt.Sprintf("<iframe src=\"%s/render/v1/%s\" width=\"%d\" height=\"%d\" frameborder=\"0\" scrolling=\"no\"></iframe>", baseURL, crid, width, height)

		if video != nil {
			document, err := video.Document()
			if err != nil {
				return Response{}, err
			}
			adMarkup = string(document)
		}

		return Response{
			RequestID:             req.ID,
			NoBid:                 false,
			Candidate:             true,
			CandidateLineItemID:   best.ID,
			CandidateBidCPMMicros: best.BidCPMMicros,
			BidID:                 bidID,
			ImpressionID:          impID,
			Price:                 price,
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
			AssetRef:              chosen.AssetMeta.AssetRef,
			AssetSHA256:           chosen.AssetMeta.Hash,
			AssetWidth:            chosen.AssetMeta.Width,
			AssetHeight:           chosen.AssetMeta.Height,
			LandingURL:            chosen.AssetMeta.LandingURL,
		}, nil
	}
	if rejected.Candidate {
		return rejected, nil
	}
	return noBid(req.ID), nil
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

func matchesTargeting(lineItem domain.LineItem, siteDomain, sitePage string, width, height int) bool {
	if len(lineItem.SiteDomains) > 0 {
		matched := false
		for _, candidate := range lineItem.SiteDomains {
			if normalizeDomain(candidate) == siteDomain {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	} else if lineItem.SiteDomain != "" && normalizeDomain(lineItem.SiteDomain) != siteDomain {
		return false
	}
	if len(lineItem.PagePathPrefixes) > 0 {
		pagePath := sitePage
		if parsed, err := url.Parse(sitePage); err == nil && parsed.Scheme != "" {
			pagePath = parsed.EscapedPath()
		}
		matched := false
		for _, prefix := range lineItem.PagePathPrefixes {
			if strings.HasPrefix(pagePath, prefix) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	} else if lineItem.SitePage != "" && lineItem.SitePage != sitePage {
		return false
	}
	if len(lineItem.BannerSizes) > 0 {
		matched := false
		for _, size := range lineItem.BannerSizes {
			if size.Width == width && size.Height == height {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	} else if (lineItem.BannerWidth > 0 || lineItem.BannerHeight > 0) && (lineItem.BannerWidth != width || lineItem.BannerHeight != height) {
		return false
	}
	return true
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
