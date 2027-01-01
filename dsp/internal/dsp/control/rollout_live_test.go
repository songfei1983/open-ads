//go:build targetinglive

package control

import (
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
	"testing"
)

func TestRolloutPausedByDefault(t *testing.T) {
	s, h, line := previewDraft(t)
	publishDraft(t, h, "line-items/"+line.ID, 1, 202)
	p, err := s.approveSlate(t.Context(), slateRules(t, s, []LineItem{line}))
	if err != nil {
		t.Fatal(err)
	}
	send := signedPreview(t, s, p, "USD", false)
	send(403, false)
	for range 2 {
		if e := s.pausePreview(t.Context(), p); e != nil {
			t.Fatal(e)
		}
	}
	if s.enablePreview(t.Context(), p, p.key, coarseV1) == nil {
		t.Fatal("late enable")
	}
	send(403, false)
}

func readyPreview(t *testing.T, s *SQLStore, p *approvedPreview) {
	t.Helper()
	if err := s.enablePreview(t.Context(), p, p.key, coarseV1); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewRollout(t *testing.T) {
	ctx := t.Context()
	s, h, line := previewDraft(t)
	path := "line-items/" + line.ID
	publishDraft(t, h, path, 1, 202)
	approve := func() *approvedPreview {
		p, e := s.approveSlate(t.Context(), slateRules(t, s, []LineItem{line}))
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := approve()
	foreign := controlStore(t)
	bad := tg.Edition{Tenant: p.key.Tenant, Manifest: "old"}
	if s.enablePreview(ctx, p, bad, coarseV1) == nil || foreign.enablePreview(ctx, p, p.key, coarseV1) == nil || s.enablePreview(ctx, p, p.key, "identity") == nil {
		t.Fatal("scope")
	}
	send := signedPreview(t, s, p, "USD", false)
	send(403, false)
	readyPreview(t, s, p)
	send(200, true)
	if foreign.pausePreview(ctx, p) == nil {
		t.Fatal("foreign pause")
	}
	send(200, true)
	if e := s.pausePreview(ctx, p); e != nil {
		t.Fatal(e)
	}
	send(403, false)
	again := approve()
	if s.enablePreview(ctx, again, again.key, coarseV1) == nil {
		t.Fatal("reactivation")
	}
	signedPreview(t, s, again, "USD", false)(403, false)
	line.BidCPMMicros++
	adminCall(t, h, "PUT", path, line, 200, &line)
	publishDraft(t, h, path, 2, 202)
	next := approve()
	check := signedPreview(t, s, next, "USD", false)
	check(403, false)
	readyPreview(t, s, next)
	send(403, false)
	if err := s.pausePreview(ctx, p); err != nil {
		t.Fatal(err)
	}
	check(200, true)
	if s.enablePreview(ctx, p, p.key, coarseV1) == nil {
		t.Fatal("stale")
	}
	if e := s.withdrawPreview(ctx, next); e != nil {
		t.Fatal(e)
	}
	check(403, false)
}
