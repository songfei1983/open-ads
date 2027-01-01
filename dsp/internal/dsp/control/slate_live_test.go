//go:build targetinglive

package control

import (
	"cmp"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

func TestPublishedSlate(t *testing.T) {
	s, h, line := previewDraft(t)
	ctx := t.Context()
	publishDraft(t, h, "line-items/"+line.ID, 1, 202)
	other := line
	other.ID = ""
	other.Version = 0
	adminCall(t, h, "POST", "line-items", other, 201, &other)
	path := "line-items/" + other.ID
	adminCall(t, h, "PUT", path, other, 200, &other)
	publishDraft(t, h, path, 2, 202)
	high := line
	high.ID = ""
	high.Version = 0
	high.BidCPMMicros++
	adminCall(t, h, "POST", "line-items", high, 201, &high)
	publishDraft(t, h, "line-items/"+high.ID, 1, 202)
	items := []LineItem{line, other, high}
	rules := slateRules(t, s, items)
	rejectIncomplete(t, s, rules)
	p, err := s.approveSlate(ctx, rules)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(rules)
	again, err := s.approveSlate(ctx, rules)
	if err != nil || again.key != p.key {
		t.Fatal("unstable generation", err)
	}
	if controlStore(t).previewCurrent(ctx, p) {
		t.Fatal("foreign tenant")
	}
	readyPreview(t, s, p)
	checkSlate(t, s, p, rules)
	old := signedPreview(t, s, p, "USD", false)
	other.BidCPMMicros++
	adminCall(t, h, "PUT", path, other, 200, &other)
	old(403, false)
	publishDraft(t, h, path, 3, 202)
	old(403, false)
	if _, err = s.approveSlate(ctx, rules); err == nil {
		t.Fatal("stale")
	}
	next, err := s.approveSlate(ctx, slateRules(t, s, items))
	if err != nil || next.key == p.key {
		t.Fatal("republish", err)
	}
	readyPreview(t, s, next)
	signedPreview(t, s, next, "USD", false)(200, true)
	if err = s.withdrawPreview(ctx, next); err != nil {
		t.Fatal(err)
	}
	signedPreview(t, s, next, "USD", false)(403, false)
	if _, err = s.approveSlate(ctx, slateRules(t, s, items)); err == nil {
		t.Fatal("revival")
	}
}

func slateRules(t *testing.T, s *SQLStore, items []LineItem) []previewRule {
	t.Helper()
	raw := []string{
		`{"version":1,"include.country":["US"],"include.region":["US-CA"],"include.os":["ios"],"include.version":["ios/17.1"],"include.device":["mobile"],"include.language":["en"],"include.carrier":["test-a"]}`,
		`{"version":1,"include.language":["en"]}`,
		`{"version":1,"include.country":["US"],"exclude.region":["US-CA"]}`,
	}
	out := make([]previewRule, 0, len(items))
	for i, item := range items {
		a, err := s.previewStamp(t.Context(), item.ID)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, previewRule{a, []byte(raw[i])})
	}
	return out
}

func checkSlate(t *testing.T, s *SQLStore, p *approvedPreview, rules []previewRule) {
	t.Helper()
	m, err := s.LoadPublishedManifest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		currency, country string
		n                 int
	}{{"USD", "USA", 2}, {"EUR", "USA", 0}, {"USD", "", 1}} {
		done := make(chan struct{}, 1)
		var got decision.PreviewResult
		var ids []string
		audit := func(r decision.Request, q tg.Query, snap tg.Snapshot, result decision.PreviewResult) {
			defer func() { done <- struct{}{} }()
			got = result
			for _, rule := range rules {
				a := rule.stamp
				id := hex.EncodeToString(a.Line[:])
				policy, e := tg.Compile(a.Scope, rule.raw)
				if e != nil {
					t.Error(e)
					return
				}
				if policy.MatchSynthetic(tg.SourceRequest{Scope: a.Scope, Opportunity: q.Opportunity, At: q.At}, func(tg.SourceRequest, []string) bool { return true }, func(tg.SourceRequest, []string) tg.Snapshot { return snap }) && decision.LegacyPreviewEligible(m, id, r, q.At, previewWhitelist()) {
					ids = append(ids, id)
				}
			}
			slices.SortFunc(ids, func(a, b string) int {
				return cmp.Or(cmp.Compare(m.LineItems[b].BidCPMMicros, m.LineItems[a].BidCPMMicros), cmp.Compare(a, b))
			})
		}
		sendPreview(t, s, p, tc.currency, false, tc.country, audit)(200, tc.n > 0)
		select {
		case <-done:
		default:
			t.Fatal("no audit")
		}
		first := ""
		if len(ids) > 0 {
			first = ids[0]
		}
		if len(ids) != tc.n || !slices.Equal(got.IDs, ids) || !got.Winner.NoBid || got.Winner.CandidateLineItemID != first {
			t.Fatalf("scan=%v got=%v winner=%s", ids, got.IDs, got.Winner.CandidateLineItemID)
		}
	}
}

func rejectIncomplete(t *testing.T, s *SQLStore, rules []previewRule) {
	t.Helper()
	ctx := t.Context()
	if _, err := s.approveSlate(ctx, rules[:2]); err == nil {
		t.Fatal("partial")
	}
	bad := slices.Clone(rules)
	bad[2] = bad[1]
	if _, err := s.approveSlate(ctx, bad); err == nil {
		t.Fatal("duplicate")
	}

	bad = slices.Clone(rules)
	bad[2].raw = []byte(`{"version":2,"include.country":["US"]}`)
	if _, err := s.approveSlate(ctx, bad); err == nil {
		t.Fatal("unsupported version")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_preview_approval WHERE tenant=?", s.tenantID).Scan(&n); err != nil || n != 0 {
		t.Fatal("partial seals", n, err)
	}
}
