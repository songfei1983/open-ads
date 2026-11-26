package decision

import (
	"context"
	"errors"
	"fmt"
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
type FixtureDecisioner struct {
	ManifestVersion string
	Whitelist       []domain.WhiteListEntry
	Reserver        lease.Reserver
	TokenCodec      *lease.TokenCodec
	BaseNoticeURL   string
	TenantID        string
}

func (f FixtureDecisioner) Decide(ctx context.Context, req Request) (Response, error) {
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	var man *snapshot.Manifest
	var err error
	if f.ManifestVersion == "" {
		man, _, err = snapshot.LoadCurrent()
	} else {
		man, err = snapshot.Load(f.ManifestVersion)
	}
	if err != nil {
		return noBid(req.ID), nil
	}
	if req.ImpressionCount != 1 || req.BannerWidth <= 0 || req.BannerHeight <= 0 {
		return noBid(req.ID), nil
	}

	domainName := normalizeDomain(req.SiteDomain)
	now := time.Now().UTC()
	lineItemIDs := make([]string, 0, len(man.LineItems))
	for id := range man.LineItems {
		lineItemIDs = append(lineItemIDs, id)
	}
	sort.Strings(lineItemIDs)
	var best domain.LineItem
	for _, lineItemID := range lineItemIDs {
		lineItem := man.LineItems[lineItemID]
		campaign, ok := man.Campaigns[lineItem.CampaignID]
		if !ok || !campaign.Active || !withinSchedule(now, campaign.StartsAt, campaign.EndsAt) {
			continue
		}
		lineItemStartsAt := time.Time{}
		if lineItem.StartsAt != nil {
			lineItemStartsAt = *lineItem.StartsAt
		}
		if !lineItem.Active || !withinSchedule(now, lineItemStartsAt, lineItem.EndsAt) || !currencyMatches(lineItem.Currency, req.Currencies) {
			continue
		}
		if !matchesTargeting(lineItem, domainName, req.SitePage, req.BannerWidth, req.BannerHeight) || !hasValidCreative(man, lineItem, f.Whitelist) {
			continue
		}
		if best.ID == "" || lineItem.BidCPMMicros > best.BidCPMMicros || lineItem.BidCPMMicros == best.BidCPMMicros && lineItem.ID < best.ID {
			best = lineItem
		}
	}
	if best.ID != "" {
		if f.Reserver == nil {
			// A valid bid remains forbidden until the budget reservation succeeds.
			return Response{RequestID: req.ID, NoBid: true, NoBidReason: 2, Candidate: true,
				CandidateLineItemID: best.ID, CandidateBidCPMMicros: best.BidCPMMicros}, nil
		}

		spendRisk, _ := domain.CalculateSpendFromCPM(domain.Micros(best.BidCPMMicros), 1)
		if spendRisk <= 0 {
			spendRisk = 1
		}

		budgetStarted := time.Now()
		demands, err := f.budgetDemands(ctx, best.ID, now, spendRisk)
		if err != nil {
			slog.WarnContext(ctx, "DSP budget lookup failed", slog.String("request_id", observability.RequestIDFromContext(ctx)),
				slog.String("line_item", best.ID), slog.Duration("budget_lookup_duration", time.Since(budgetStarted)), slog.Any("error", err))
			return Response{RequestID: req.ID, NoBid: true, NoBidReason: 2, Candidate: true,
				CandidateLineItemID: best.ID, CandidateBidCPMMicros: best.BidCPMMicros}, err
		}

		resUUID, _ := domain.NewUUIDv7()
		resID := "res-" + resUUID
		reserveStarted := time.Now()
		res, err := f.Reserver.ReserveForBid(ctx, resID, demands, now)
		if err != nil {
			// Safe fail-closed no-bid when budget is insufficient or unavailable.
			slog.WarnContext(ctx, "DSP budget reservation failed", slog.String("request_id", observability.RequestIDFromContext(ctx)),
				slog.String("line_item", best.ID),
				slog.Duration("budget_lookup_duration", reserveStarted.Sub(budgetStarted)),
				slog.Duration("budget_reserve_duration", time.Since(reserveStarted)), slog.Any("error", err))
			if errors.Is(err, lease.ErrInsufficientBudget) {
				err = nil
			}
			return Response{
				RequestID:             req.ID,
				NoBid:                 true,
				NoBidReason:           2,
				Candidate:             true,
				CandidateLineItemID:   best.ID,
				CandidateBidCPMMicros: best.BidCPMMicros,
			}, err
		}

		bidUUID, _ := domain.NewUUIDv7()
		bidID := "bid-" + bidUUID
		impID := "1"
		price := float64(best.BidCPMMicros) / 1_000_000.0
		crid := ""
		var chosen domain.Creative
		for _, creativeID := range best.CreativeIDs {
			candidate, ok := man.Creatives[creativeID]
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
		width, height := req.BannerWidth, req.BannerHeight
		if width <= 0 && len(best.BannerSizes) > 0 {
			width, height = best.BannerSizes[0].Width, best.BannerSizes[0].Height
		}
		adMarkup := fmt.Sprintf("<iframe src=\"%s/render/v1/%s\" width=\"%d\" height=\"%d\" frameborder=\"0\" scrolling=\"no\"></iframe>", baseURL, crid, width, height)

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
	return noBid(req.ID), nil
}

func (f FixtureDecisioner) budgetDemands(ctx context.Context, lineItemID string, now time.Time, amount domain.Micros) ([]lease.Demand, error) {
	demands := make([]lease.Demand, 0, 2)
	for _, period := range []string{"daily", "lifetime"} {
		for _, scope := range []string{lineItemID + ":" + period, period} {
			available, err := f.Reserver.AvailableForBid(ctx, scope, now)
			if err != nil {
				return nil, err
			}
			if available > 0 {
				demands = append(demands, lease.Demand{ScopeID: scope, AmountMicros: amount})
				break
			}
		}
	}
	if len(demands) == 0 {
		available, err := f.Reserver.AvailableForBid(ctx, lineItemID, now)
		if err != nil {
			return nil, err
		}
		scope := "daily"
		if available > 0 {
			scope = lineItemID
		}
		demands = append(demands, lease.Demand{ScopeID: scope, AmountMicros: amount})
	}
	return demands, nil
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

func hasValidCreative(manifest *snapshot.Manifest, lineItem domain.LineItem, whitelist []domain.WhiteListEntry) bool {
	for _, creativeID := range lineItem.CreativeIDs {
		creative, ok := manifest.Creatives[creativeID]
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
