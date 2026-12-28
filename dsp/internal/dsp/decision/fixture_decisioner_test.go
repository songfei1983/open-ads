package decision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

type scriptedReserver struct {
	lease.Reserver
	failures []error
	scopes   []string
}

func (r *scriptedReserver) ReserveForBid(_ context.Context, id string, demands []lease.Demand, _ time.Time) (lease.Reservation, error) {
	i := len(r.scopes)
	r.scopes = append(r.scopes, demands[0].ScopeID)
	if i < len(r.failures) {
		return lease.Reservation{}, r.failures[i]
	}
	return lease.Reservation{ID: id, Demands: demands}, nil
}

func TestDecisionReservationSequence(t *testing.T) {
	version, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	m := inventory(3, t.Name()+"-"+version)
	for id, item := range m.LineItems {
		item.SiteDomains, item.IncludeSegments, item.ExcludeSegments = nil, nil, nil
		m.LineItems[id] = item
	}
	if err := snapshot.Register(m); err != nil {
		t.Fatal(err)
	}
	codec, err := lease.NewTokenCodec("v1", make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := FixtureDecisioner{ManifestVersion: m.Version, Whitelist: []domain.WhiteListEntry{{Host: "assets.example.com", MIME: "image/png"}}, BudgetFallback: true, TokenCodec: codec}
	unavailable := errors.New("unavailable")
	short := fmt.Errorf("reserve: %w", lease.ErrInsufficientBudget)
	const first, second = "line-00002", "line-00001"
	for _, tc := range []struct {
		name           string
		failures       []error
		wantLine       string
		wantErr        error
		noBid, emptyID bool
	}{
		{name: "success", wantLine: first},
		{name: "invalid claims preserve tokenless bid", wantLine: first, emptyID: true},
		{name: "fallback", failures: []error{short}, wantLine: second},
		{name: "only one retry", failures: []error{short, short}, wantLine: second, noBid: true},
		{name: "uncertain failure", failures: []error{unavailable}, wantLine: first, noBid: true, wantErr: unavailable},
		{name: "uncertain fallback", failures: []error{short, unavailable}, wantLine: second, noBid: true, wantErr: unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			policy := f
			r := &scriptedReserver{failures: tc.failures}
			policy.Reserver = r
			req := Request{ID: "auction", ImpressionCount: 1, BannerWidth: 300, BannerHeight: 250, Currencies: []string{"USD"}}
			if tc.emptyID {
				req.ID = ""
			}
			got, err := policy.Decide(t.Context(), req)
			if !errors.Is(err, tc.wantErr) || got.NoBid != tc.noBid || !got.Candidate || got.CandidateLineItemID != tc.wantLine {
				t.Fatalf("got %+v, %v", got, err)
			}
			want := []string{first + ":daily"}
			if tc.wantLine == second {
				want = append(want, second+":daily")
			}
			if !slices.Equal(r.scopes, want) {
				t.Fatalf("reserved %v, want %v", r.scopes, want)
			}
			hasToken := !tc.noBid && !tc.emptyID
			verifyReference(t, got, hasToken)
		})
	}
}

type failedCatalog struct{ err error }

func (c failedCatalog) VideoCreatives(context.Context) ([]domain.VideoCreative, error) {
	return nil, c.err
}

func TestDecisionInputOrder(t *testing.T) {
	failure := errors.New("catalog failure")
	for _, tc := range []struct {
		name    string
		catalog VideoCatalog
		wantErr error
	}{
		{"missing catalog", nil, nil},
		{"catalog read precedes dimensions", failedCatalog{failure}, failure},
		{"cancel before catalog", failedCatalog{failure}, context.Canceled},
		{"timeout before catalog", failedCatalog{failure}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			switch {
			case errors.Is(tc.wantErr, context.Canceled):
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case errors.Is(tc.wantErr, context.DeadlineExceeded):
				c, cancel := context.WithDeadline(ctx, time.Time{})
				defer cancel()
				ctx = c
			}
			got, err := (FixtureDecisioner{Videos: tc.catalog}).Decide(ctx, Request{ID: "a", Video: &VideoRequest{}})
			want := Response{}
			if tc.wantErr == nil {
				want = Response{RequestID: "a", NoBid: true, NoBidReason: 2}
			}
			if got != want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestTargetingPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name string
		item domain.LineItem
		want bool
	}{
		{"unrestricted", domain.LineItem{}, true},
		{"domain list shadows exact", domain.LineItem{SiteDomain: "news.test", SiteDomains: []string{"other.test"}}, false},
		{"normalized list", domain.LineItem{SiteDomain: "other.test", SiteDomains: []string{"first.test", " NEWS.Test."}}, true},
		{"escaped page prefix", domain.LineItem{SitePage: "missing", PagePathPrefixes: []string{"/other", "/a%2Fb"}}, true},
		{"prefix shadows exact", domain.LineItem{SitePage: "https://news.test/a%2Fb", PagePathPrefixes: []string{"/a/b"}}, false},
		{"partial size", domain.LineItem{BannerWidth: 300}, false},
		{"sizes shadow exact", domain.LineItem{BannerWidth: 300, BannerHeight: 250, BannerSizes: []domain.BannerSize{{Width: 320, Height: 50}}}, false},
		{"secondary size", domain.LineItem{BannerSizes: []domain.BannerSize{{Width: 320, Height: 50}, {Width: 300, Height: 250}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchesTargeting(tc.item, "news.test", "https://news.test/a%2Fb", 300, 250); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func verifyReference(t *testing.T, got Response, hasToken bool) {
	t.Helper()
	if (got.ReservationToken != "") != hasToken || strings.Contains(got.WinNoticeURL, "&ref=") != hasToken || strings.Contains(got.LossNoticeURL, "&ref=") != hasToken {
		t.Fatal("inconsistent reservation reference")
	}
}
