//go:build targetinglive

package decision

import (
	"context"
	"encoding/hex"
	"iter"
	"slices"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

type ContextRule struct {
	Scope tg.Scope
	Raw   []byte
}
type PreviewBook struct {
	index  *tg.Index
	lines  []snapshot.Candidate
	engine FixtureDecisioner
}
type PreviewResult struct {
	MatchElapsed time.Duration
	Winner       Response
	IDs          []string
	Recalled     int
}

// CompilePreview is a synthetic control-plane operation. Require explicit
// coverage of every line rather than treating a missing extension as open.
func CompilePreview(key tg.Edition, m *snapshot.Manifest, rules map[string]ContextRule, whitelist []domain.WhiteListEntry) (*PreviewBook, error) {
	if m == nil || m.Version != key.Manifest || len(m.LineItems) != len(rules) || len(rules) > 10000 {
		return nil, tg.ErrPolicy
	}
	lines, err := snapshot.PreviewRanks(m)
	if err != nil {
		return nil, err
	}
	policies := make([]tg.Policy, len(lines))
	for i, line := range lines {
		r := rules[line.Item.ID]
		if r.Scope.Tenant != key.Tenant || hex.EncodeToString(r.Scope.Line[:]) != line.Item.ID {
			return nil, tg.ErrPolicy
		}
		policies[i], err = tg.Compile(r.Scope, r.Raw)
		if err != nil {
			return nil, err
		}
	}
	idx, err := tg.Publish(key, policies)
	if err != nil {
		return nil, err
	}
	return &PreviewBook{index: idx, lines: lines, engine: FixtureDecisioner{Whitelist: slices.Clone(whitelist)}}, nil
}

// Preview uses native eligibility and selection without a budget reserver.
// A candidate is a ranking result only. This endpoint can never issue a bid.
func (b *PreviewBook) Preview(ctx context.Context, r Request, q tg.Query, src tg.Source) (PreviewResult, error) {
	if err := ctx.Err(); err != nil {
		return PreviewResult{}, err
	}
	if b == nil || r.Video != nil || r.ImpressionCount != 1 || r.BannerWidth <= 0 || r.BannerHeight <= 0 || r.ID != hex.EncodeToString(q.Opportunity[:]) || len(r.Segments) > 0 {
		return PreviewResult{Winner: noBid(r.ID)}, nil
	}
	input := decisionInput{req: r, now: q.At, domainName: normalizeDomain(r.SiteDomain), size: domain.BannerSize{Width: r.BannerWidth, Height: r.BannerHeight}}
	start := time.Now()
	hits := b.index.Match(q, src)
	result := PreviewResult{Recalled: hits.Recalled, MatchElapsed: time.Since(start)}
	for _, rank := range hits.Ranks {
		line := &b.lines[rank]
		if _, reason := b.engine.eligible(&input, line); reason == "" {
			result.IDs = append(result.IDs, line.Item.ID)
		}
	}
	candidates := iter.Seq[snapshot.Candidate](func(yield func(snapshot.Candidate) bool) {
		for _, rank := range hits.Ranks {
			if !yield(b.lines[rank]) {
				return
			}
		}
	})
	winner, err := b.engine.choose(ctx, &input, candidates, nil)
	result.Winner = winner
	return result, err
}

// LegacyPreviewEligible checks one original manifest row without index recall.
func LegacyPreviewEligible(m *snapshot.Manifest, id string, r Request, at time.Time, allow []domain.WhiteListEntry) bool {
	line := m.LineItems[id]
	candidate := snapshot.Candidate{Item: line, Campaign: m.Campaigns[line.CampaignID], Creatives: m.Creatives}
	in := decisionInput{req: r, now: at, domainName: normalizeDomain(r.SiteDomain), size: domain.BannerSize{Width: r.BannerWidth, Height: r.BannerHeight}}
	_, reason := (FixtureDecisioner{Whitelist: allow}).eligible(&in, &candidate)
	return reason == ""
}
