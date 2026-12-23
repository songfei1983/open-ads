package decision

import (
	"context"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"strings"
	"testing"
	"time"
)

func TestMatchesVideo(t *testing.T) {
	r := &VideoRequest{Width: 640, Height: 360, MinSeconds: 5, MaxSeconds: 30, MIMEs: []string{"video/mp4"}, Protocols: []int{13}}
	if !MatchesVideo(r, 640, 360, 15, "video/mp4") {
		t.Fatal("expected match")
	}
	for _, c := range []struct {
		w, h, d int
		mime    string
	}{{320, 360, 15, "video/mp4"}, {640, 360, 31, "video/mp4"}, {640, 360, 15, "image/png"}} {
		if MatchesVideo(r, c.w, c.h, c.d, c.mime) {
			t.Fatal("unexpected match")
		}
	}
}

type videoCatalog []domain.VideoCreative

func (v videoCatalog) VideoCreatives(context.Context) ([]domain.VideoCreative, error) {
	return v, nil
}

func TestLinkedVideoBid(t *testing.T) {
	m := inventory(1, "linked-video")
	item := m.LineItems["line-00000"]
	item.IncludeSegments = nil
	item.ExcludeSegments = nil
	m.LineItems[item.ID] = item
	if err := snapshot.Register(m); err != nil {
		t.Fatal(err)
	}
	allocator := lease.NewBudgetAllocator()
	for _, scope := range []string{"daily", "lifetime"} {
		if err := allocator.InstallLease(item.ID+":"+scope, scope, 100000, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	catalog := videoCatalog{{ID: "01a26f9b7bde00000000000000000006", LineItemID: item.ID, Title: "demo video",
		MediaURL: "http://127.0.0.1:8083/video.mp4", ImpressionURL: "https://example.com/imp",
		ClickURL: "https://example.com/click", Width: 640, Height: 360, Duration: 6}}
	f := FixtureDecisioner{ManifestVersion: m.Version, Videos: catalog, Reserver: allocator, TenantID: "00000000000000000000000000000001"}
	req := Request{ID: "video-test", ImpressionCount: 1, Currencies: []string{"USD"},
		Video: &VideoRequest{Width: 640, Height: 360, MinSeconds: 1, MaxSeconds: 120, MIMEs: []string{"video/mp4"}, Protocols: []int{13}}}
	got, err := f.Decide(t.Context(), req)
	if err != nil || got.NoBid || got.CreativeID != catalog[0].ID || !strings.Contains(got.AdMarkup, "<VAST") || got.ReservationID == "" {
		t.Fatalf("video bid: %+v, %v", got, err)
	}
	req.Video.Width = 320
	got, err = f.Decide(t.Context(), req)
	if err != nil || !got.NoBid {
		t.Fatalf("mismatched video: %+v, %v", got, err)
	}
}
