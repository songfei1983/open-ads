//go:build draftlive

package decision

import (
	"context"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

// DecideSingle runs normal eligibility, reservation, and bidding against
// one request-scoped line, without publishing private data to the global index.
func (f FixtureDecisioner) DecideSingle(ctx context.Context, req Request, m *snapshot.Manifest) (Response, error) {
	if err := snapshot.Validate(m); err != nil {
		return Response{}, err
	}
	if len(m.LineItems) != 1 || len(m.Campaigns) != 1 || len(m.Creatives) != 1 || req.Video != nil || req.ImpressionCount != 1 {
		return noBid(req.ID), nil
	}
	size, _, err := f.media(ctx, req)
	if err != nil {
		return Response{}, err
	}
	input := decisionInput{req: req, size: size, domainName: normalizeDomain(req.SiteDomain), now: time.Now().UTC()}
	return f.choose(ctx, &input, func(yield func(snapshot.Candidate) bool) {
		for _, l := range m.LineItems {
			if !yield(snapshot.Candidate{Item: l, Campaign: m.Campaigns[l.CampaignID], Creatives: m.Creatives}) {
				return
			}
		}
	}, nil)
}
