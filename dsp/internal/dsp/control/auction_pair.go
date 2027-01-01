//go:build targetinglive && frequencybridge && loadpair

package control

import (
	"context"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

// PairSlate exposes only the filter and its live veto. Neither carries issue rights.
func (s *SQLStore) PairSlate(ctx context.Context, extensions map[string][]byte) (tg.Edition, *decision.PreviewBook, func(context.Context) bool, error) {
	rules := make([]previewRule, 0, len(extensions))
	for id, raw := range extensions {
		stamp, err := s.previewStamp(ctx, id)
		if err != nil {
			return tg.Edition{}, nil, nil, err
		}
		rules = append(rules, previewRule{stamp, raw})
	}
	p, err := s.approveSlate(ctx, rules)
	if err != nil {
		return tg.Edition{}, nil, nil, err
	}
	if err = s.enablePreview(ctx, p, p.key, coarseV1); err != nil {
		return tg.Edition{}, nil, nil, err
	}
	return p.key, p.book, func(c context.Context) bool { return s.previewCurrent(c, p) }, nil
}
