package http

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
)

const shadowDigest = "ad579c58801272cfb3264276b9681fdd0b96575484a94dfd7a92f1eaab777638"
const tenant = "00000000000000000000000000000001"

type countedBid struct{ calls int }

func (b *countedBid) Decide(_ context.Context, r decision.Request) (decision.Response, error) {
	b.calls++
	return decision.Response{NoBid: r.ID == "none", BidID: "fixed", ReservationID: "reserved", Price: 4.2}, nil
}

func shadowServer(path, digest, env, id string) *Server {
	cfg := &config.Config{ShadowPath: path, ShadowDigest: digest, AdminTenantID: id, Environment: env, BidTimeout: time.Second}
	s := NewServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.SetReady(true)
	s.SetDecisioner(&countedBid{})
	return s
}

const shadowPath = "../../prediction/testdata/tenant.json"

func TestShadowIsolation(t *testing.T) {
	var baseline []string
	for _, tc := range []struct{ path, digest, env, id, state string }{
		{"", "", "development", tenant, "disabled"},
		{shadowPath, shadowDigest, "development", tenant, "active"},
		{shadowPath, shadowDigest, "production", tenant, "rejected"},
		{shadowPath, shadowDigest, "development", strings.Repeat("2", 32), "rejected"},
		{shadowPath, strings.Repeat("0", 64), "development", tenant, "rejected"},
		{"missing", shadowDigest, "development", tenant, "rejected"},
	} {
		s := shadowServer(tc.path, tc.digest, tc.env, tc.id)
		for i, tag := range []string{tenant, strings.Repeat("a", 32), "", tenant, "wrong-type"} {
			id := "bid"
			if i == 3 {
				id = "none"
			}
			raw := fmt.Sprintf("%q", tag)
			if i == 4 {
				raw = "123"
			}
			body := fmt.Sprintf(`{"id":%q,"imp":[{"id":"slot","tagid":%s}]}`, id, raw)
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "POST", "/openrtb2/bid", strings.NewReader(body)))
			if rec.Code != 200 || (i != 3 && !strings.Contains(rec.Body.String(), `"reservation_id":"reserved"`)) {
				t.Fatal(rec.Body.String())
			}
			if tc.state == "disabled" {
				baseline = append(baseline, rec.Body.String())
			} else if rec.Body.String() != baseline[i] {
				t.Fatal("bid changed", tc, i)
			}
		}
		checkShadowMetrics(t, s, tc.state)
	}
}

func BenchmarkShadowBid(b *testing.B) {
	for _, enabled := range []bool{false, true} {
		b.Run(fmt.Sprintf("enabled=%v", enabled), func(b *testing.B) {
			path, digest := "", ""
			if enabled {
				path, digest = shadowPath, shadowDigest
			}
			s := shadowServer(path, digest, "development", tenant)
			if enabled && s.shadow == nil {
				b.Fatal("missing model")
			}
			body := `{"id":"bid","imp":[{"id":"slot","tagid":"` + tenant + `"}]}`
			b.ReportAllocs()
			for b.Loop() {
				rec := httptest.NewRecorder()
				s.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(b.Context(), "POST", "/openrtb2/bid", strings.NewReader(body)))
				if rec.Code != 200 {
					b.Fatal(rec.Code)
				}
			}
		})
	}
}

func checkShadowMetrics(t *testing.T, s *Server, state string) {
	t.Helper()
	if s.decisioner.(*countedBid).calls != 5 {
		t.Fatal("unexpected decision count")
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	out := rec.Body.String()
	if !strings.Contains(out, `shadow_info{state="`+state+`"`) || strings.Contains(out, tenant) {
		t.Fatal(state)
	}
	if state == "active" {
		for _, want := range []string{shadowDigest, "shadow_scored_total 2", "shadow_cold_total 1", "shadow_invalid_tag_total 2", "shadow_pctr_total 0.125085679", "shadow_pcvr_total 0.159521700"} {
			if !strings.Contains(out, want) {
				t.Error(want)
			}
		}
	} else if !strings.Contains(out, "shadow_scored_total 0") {
		t.Fatal(state)
	}
}
