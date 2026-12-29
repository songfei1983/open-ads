package auction_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/audience"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/dmp"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

const (
	placementID = "018f7a3b2c9d7e1fa3b4c5d6e7f89005"
	creativeID  = "018f7a3b2c9d7e1fa3b4c5d6e7f89008"
	assetSHA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func creative() snapshot.Creative {
	return snapshot.Creative{ID: creativeID, AssetRef: "as:018f7a3b2c9d7e1fa3b4c5d6e7f89001:" + assetSHA,
		AssetSHA256: assetSHA, Width: 728, Height: 90, MIMEType: "image/png",
		LandingURLHost: "publisher.test", LandingURL: "https://publisher.test/landing",
		Status: snapshot.StatusActive, Version: 1}
}

func manifestFor(endpoints ...snapshot.DSPEndpoint) *snapshot.Manifest {
	return &snapshot.Manifest{
		Version: snapshot.FormatVersion(1),
		Publishers: map[string]snapshot.Publisher{
			"018f7a3b2c9d7e1fa3b4c5d6e7f89001": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89001", Status: snapshot.StatusActive},
		},
		Properties: map[string]snapshot.Property{
			"018f7a3b2c9d7e1fa3b4c5d6e7f89002": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89002", PublisherID: "018f7a3b2c9d7e1fa3b4c5d6e7f89001", Status: snapshot.StatusActive},
		},
		AuctionPolicies: map[string]snapshot.AuctionPolicy{
			"018f7a3b2c9d7e1fa3b4c5d6e7f89003": {ID: "018f7a3b2c9d7e1fa3b4c5d6e7f89003", At: 1, TieBreaker: snapshot.TieBreakerPriorityThenHash,
				FloorEnforcement: snapshot.FloorEnforcementStrict, CurrencyPolicy: snapshot.CurrencyPolicyExactMatch, Status: snapshot.StatusActive},
		},
		Placements: map[string]snapshot.Placement{
			placementID: {ID: placementID, PropertyID: "018f7a3b2c9d7e1fa3b4c5d6e7f89002", AuctionPolicyID: "018f7a3b2c9d7e1fa3b4c5d6e7f89003",
				Width: 728, Height: 90, FloorCPMMicros: 1_000_000, Currency: "USD", Status: snapshot.StatusActive},
		},
		DSPEndpoints: func() map[string]snapshot.DSPEndpoint {
			result := make(map[string]snapshot.DSPEndpoint)
			for _, endpoint := range endpoints {
				result[endpoint.ID] = endpoint
			}
			return result
		}(),
	}
}

func engine() *auction.Engine {
	return auction.NewEngine(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), auction.AllowPrivateTargets())
}

func bidder(t *testing.T, price float64, mutate func(map[string]any)) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		creative := creative()
		bid := map[string]any{
			"id": "bid-1", "impid": "1", "price": price, "crid": creativeID, "cid": "campaign-1",
			"w": 728, "h": 90, "nurl": "http://127.0.0.1/win", "lurl": "http://127.0.0.1/loss", "burl": "http://127.0.0.1/bill",
			"ext": map[string]any{
				"reservation_ref": "reservation-token", "notice_replay_safe": true,
				"openads": map[string]any{
					"asset_ref": creative.AssetRef, "asset_sha256": creative.AssetSHA256,
					"asset_width_px": 728, "asset_height_px": 90, "landing_url": creative.LandingURL,
				},
			},
		}
		response := map[string]any{
			"id": "auction-1", "cur": "USD",
			"seatbid": []any{map[string]any{"bid": []any{bid}}},
		}
		if mutate != nil {
			mutate(response)
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server, &calls
}

func endpoint(id string, priority int, url string) snapshot.DSPEndpoint {
	return snapshot.DSPEndpoint{ID: id, Name: id, BidURL: url, OpenRTBProfile: "openrtb2.6",
		CallbackHosts: []string{"127.0.0.1"}, Priority: priority, TimeoutMS: 200, Status: snapshot.StatusActive,
		CreativeWhitelist: map[string]snapshot.Creative{creativeID: creative()}}
}

func request() auction.Request {
	return auction.Request{AuctionID: "auction-1", PlacementID: placementID, Width: 728, Height: 90,
		Currency: "USD", FloorCPMMicros: 1_000_000, TMax: 150 * time.Millisecond}
}

func TestRunRejectsBeforeDispatch(t *testing.T) {
	bad := request()
	bad.Device = json.RawMessage("{")
	active := manifestFor(endpoint("one", 1, "https://one.test"))
	for _, tc := range []struct {
		name     string
		manifest *snapshot.Manifest
		req      auction.Request
		reason   string
	}{
		{"nil snapshot", nil, request(), "no_snapshot"},
		{"zero placement", active, auction.Request{}, "placement_not_active"},
		{"no endpoints", manifestFor(), request(), "no_dsp_endpoints"},
		{"encoding failure", active, bad, "request_encode_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine()
			e.Client = &http.Client{Transport: noticeTransport(func(r *http.Request) (*http.Response, error) {
				t.Errorf("unexpected request to %s", r.URL)
				return nil, context.Canceled
			})}
			got := e.Run(t.Context(), tc.manifest, tc.req)
			want := auction.Outcome{AuctionID: tc.req.AuctionID, Rejections: []string{tc.reason}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestRunCancelsConcurrentBidders(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	e := engine()
	var started, finished atomic.Int32
	e.Client = &http.Client{Transport: noticeTransport(func(r *http.Request) (*http.Response, error) {
		if started.Add(1) == 2 {
			cancel()
		}
		<-r.Context().Done()
		finished.Add(1)
		return nil, r.Context().Err()
	})}
	first, second := endpoint("one", 1, "https://one.test"), endpoint("two", 2, "https://two.test")
	first.TimeoutMS, second.TimeoutMS = 0, 0
	req := request()
	req.TMax = 3 * time.Second
	got := e.Run(ctx, manifestFor(first, second), req)
	want := auction.Outcome{AuctionID: req.AuctionID, Rejections: []string{"dsp_error", "dsp_error"}}
	if finished.Load() != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("completed %d requests, got %+v, want %+v", finished.Load(), got, want)
	}
}

func TestHighestPriceWinsAndLoserIsNotified(t *testing.T) {
	low, _ := bidder(t, 1.5, nil)
	high, _ := bidder(t, 2.5, nil)
	manifest := manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, low.URL),
		endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 20, high.URL))
	outcome := engine().Run(context.Background(), manifest, request())
	if !outcome.Filled || outcome.Winner.CPMMicros != 2_500_000 {
		t.Fatalf("unexpected outcome: %+v", outcome)
	}
	if len(outcome.Losers) != 1 || len(outcome.Notices) != 2 {
		t.Fatalf("expected one loss and one win: %+v", outcome)
	}
	loss, win := outcome.Notices[0], outcome.Notices[1]
	if !loss.ReplaySafe || loss.Reason != auction.LossHigherBid || loss.EndpointID != outcome.Losers[0].EndpointID ||
		!win.ReplaySafe || win.Reason != 0 || win.EndpointID != outcome.Winner.EndpointID {
		t.Fatalf("expected replay-safe loss before win: %+v", outcome.Notices)
	}
}

func TestPriorityAndHashBreakPriceTies(t *testing.T) {
	first, _ := bidder(t, 2.0, nil)
	second, _ := bidder(t, 2.0, nil)
	manifest := manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 20, first.URL),
		endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 5, second.URL))
	outcome := engine().Run(context.Background(), manifest, request())
	if !outcome.Filled || outcome.Winner.Priority != 5 {
		t.Fatalf("expected lower priority number to win the tie: %+v", outcome.Winner)
	}
}

func TestSlowBidderDoesNotDelayWinner(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(120 * time.Millisecond)
		if _, err := w.Write([]byte(`{"id":"auction-1","nbr":2}`)); err != nil {
			t.Error(err)
		}
	}))
	defer slow.Close()
	fast, _ := bidder(t, 2.0, nil)
	slowEndpoint := endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, slow.URL)
	slowEndpoint.TimeoutMS = 10
	manifest := manifestFor(slowEndpoint, endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 20, fast.URL))
	started := time.Now()
	outcome := engine().Run(context.Background(), manifest, request())
	if !outcome.Filled || time.Since(started) > 100*time.Millisecond {
		t.Fatalf("slow bidder blocked the auction: %+v in %v", outcome, time.Since(started))
	}
}

func TestBelowFloorAndUnsafeBidsAreRejected(t *testing.T) {
	below, _ := bidder(t, 0.5, nil)
	outcome := engine().Run(context.Background(), manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, below.URL)), request())
	if outcome.Filled || !contains(outcome.Rejections, "below_floor") {
		t.Fatalf("expected below floor rejection: %+v", outcome)
	}
	unsafe, _ := bidder(t, 2.0, func(response map[string]any) {
		seat := response["seatbid"].([]any)[0].(map[string]any)
		bid := seat["bid"].([]any)[0].(map[string]any)
		bid["lurl"] = "http://evil.example/loss"
	})
	outcome = engine().Run(context.Background(), manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 10, unsafe.URL)), request())
	if outcome.Filled {
		t.Fatal("bid with a non-allowlisted callback host must be rejected")
	}
}

func TestCreativeMetadataMismatchIsRejected(t *testing.T) {
	mismatch, _ := bidder(t, 2.0, func(response map[string]any) {
		seat := response["seatbid"].([]any)[0].(map[string]any)
		bid := seat["bid"].([]any)[0].(map[string]any)
		bid["crid"] = "018f7a3b2c9d7e1fa3b4c5d6e7f89099"
	})
	outcome := engine().Run(context.Background(), manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, mismatch.URL)), request())
	if outcome.Filled || !contains(outcome.Rejections, "creative_not_whitelisted") {
		t.Fatalf("expected creative whitelist rejection: %+v", outcome)
	}
}

func TestCurrencyMismatchAndWrongResponseIDAreRejected(t *testing.T) {
	wrongCurrency, _ := bidder(t, 2.0, func(response map[string]any) {
		response["cur"] = "EUR"
	})
	outcome := engine().Run(context.Background(), manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, wrongCurrency.URL)), request())
	if outcome.Filled || !contains(outcome.Rejections, "currency_mismatch") {
		t.Fatalf("expected currency rejection: %+v", outcome)
	}
	wrongID, _ := bidder(t, 2.0, func(response map[string]any) {
		response["id"] = "other-auction"
	})
	outcome = engine().Run(context.Background(), manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 10, wrongID.URL)), request())
	if outcome.Filled {
		t.Fatal("mismatched response id must not win")
	}
}

func TestNotifyDeliversLossNoticeWithMacros(t *testing.T) {
	var delivered atomic.Int32
	noticeTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered.Add(1)
		if r.Header.Get("X-Notice-ID") == "" {
			t.Error("missing notice id")
		}
		if strings.Contains(r.URL.RawQuery, "${") {
			t.Error("notice macros were not expanded")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer noticeTarget.Close()
	low, _ := bidder(t, 1.5, func(response map[string]any) {
		seat := response["seatbid"].([]any)[0].(map[string]any)
		bid := seat["bid"].([]any)[0].(map[string]any)
		bid["lurl"] = noticeTarget.URL + "/loss?reason=${AUCTION_LOSS}&price=${AUCTION_PRICE}"
		bid["nurl"] = noticeTarget.URL + "/win?price=${AUCTION_PRICE}"
	})
	high, _ := bidder(t, 2.5, func(response map[string]any) {
		seat := response["seatbid"].([]any)[0].(map[string]any)
		bid := seat["bid"].([]any)[0].(map[string]any)
		bid["nurl"] = noticeTarget.URL + "/win?price=${AUCTION_PRICE}"
	})
	manifest := manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, low.URL),
		endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 20, high.URL))
	outcome := engine().Run(context.Background(), manifest, request())
	engine().Notify(context.Background(), outcome)
	deadline := time.Now().Add(time.Second)
	for delivered.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if delivered.Load() != 2 {
		t.Fatalf("expected win and loss notices, got %d", delivered.Load())
	}
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func TestOnlyConfiguredBidderReceivesAudienceSignature(t *testing.T) {
	e := engine()
	e.AudienceKey = strings.Repeat("k", 32)
	e.AudienceTenant = placementID
	var signed, other atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		sig := r.Header.Get(audience.Header)
		if r.URL.Path == "/openrtb2/bid" {
			if !audience.Verify(e.AudienceKey, e.AudienceTenant, body, sig, time.Now()) || !strings.Contains(string(body), "demo-readers") {
				t.Error("missing signed segments")
			}
			signed.Add(1)
		} else {
			if sig != "" || strings.Contains(string(body), "demo-readers") {
				t.Error("unexpected audience material")
			}
			other.Add(1)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	e.AudienceURL = server.URL + "/openrtb2/bid"
	req := request()
	req.Segments = []dmp.Segment{{ID: "demo-readers"}}
	e.Run(t.Context(), manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, e.AudienceURL), endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89011", 20, server.URL+"/other")), req)
	if signed.Load() != 1 || other.Load() != 1 {
		t.Fatal("unexpected fanout")
	}
}

func TestBidderDeadlineUsesParentBudget(t *testing.T) {
	until := time.Now().Add(300 * time.Millisecond)
	ctx, cancel := context.WithDeadline(t.Context(), until)
	defer cancel()
	received := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Get("X-OpenAds-Bid-Deadline-Ms")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ep := endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, server.URL)
	ep.TimeoutMS = 1000
	req := request()
	req.TMax = time.Second
	engine().Run(ctx, manifestFor(ep), req)
	select {
	case got := <-received:
		if got != fmt.Sprint(until.UnixMilli()) {
			t.Errorf("wrong deadline %s", got)
		}
	case <-ctx.Done():
		t.Fatal("no bid received")
	}
}

func TestRejectWinnerPreservesOtherLosses(t *testing.T) {
	for _, winURL := range []string{"", "https://dsp.test/win"} {
		for _, lossURL := range []string{"", "https://dsp.test/loss"} {
			prior := auction.Notice{Reason: auction.LossHigherBid, NoticeID: "prior"}
			o := auction.Outcome{AuctionID: "auction", Filled: true, Winner: auction.Bid{
				BidID: "bid", EndpointID: "dsp", NURL: winURL, LURL: lossURL, CPMMicros: 2500000, NoticeReplaySafe: true,
			}, Notices: []auction.Notice{prior}}
			if winURL != "" {
				o.Notices = append(o.Notices, auction.Notice{URL: winURL, NoticeID: "win"})
			}
			o.RejectWinner()
			o.RejectWinner()
			if o.Filled || len(o.Notices) == 0 || o.Notices[0] != prior {
				t.Fatalf("lost prior notice: %+v", o)
			}
			if lossURL == "" {
				if len(o.Notices) != 1 {
					t.Fatalf("unexpected callback: %+v", o.Notices)
				}
				continue
			}
			if len(o.Notices) != 2 {
				t.Fatalf("unexpected notices: %+v", o.Notices)
			}
			checkWinnerLoss(t, o.Notices[1], lossURL)

		}
	}
}

func checkWinnerLoss(t *testing.T, n auction.Notice, lossURL string) {
	t.Helper()
	if n.Reason != auction.LossExchangeFilter || n.URL != lossURL || n.NoticeID == "" || n.NoticeID == "win" || !n.ReplaySafe || n.PriceMicros != 2500000 {
		t.Fatalf("invalid loss: %+v", n)
	}
}

func TestRejectedBidLossContract(t *testing.T) {
	for _, tc := range []struct {
		field  string
		value  any
		reason string
	}{
		{"impid", "2", "invalid_response"},
		{"price", -1, "invalid_response"},
		{"id", "", "invalid_response"},
		{"reservation_ref", "", "invalid_response"},
		{"w", 729, "creative_not_whitelisted"},
		{"asset_ref", "other", "creative_not_whitelisted"},
		{"asset_height_px", 91, "creative_not_whitelisted"},
		{"landing_url", "https://other.test", "creative_not_whitelisted"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			server, _ := bidder(t, 2, func(response map[string]any) {
				seat := response["seatbid"].([]any)[0].(map[string]any)
				bid := seat["bid"].([]any)[0].(map[string]any)
				ext := bid["ext"].(map[string]any)
				target := bid
				switch tc.field {
				case "reservation_ref":
					target = ext
				case "asset_ref", "asset_height_px", "landing_url":
					target = ext["openads"].(map[string]any)
				}
				target[tc.field] = tc.value
			})
			got := engine().Run(t.Context(), manifestFor(endpoint("one", 1, server.URL)), request())
			if got.Filled || !contains(got.Rejections, tc.reason) || len(got.Notices) != 1 || got.Notices[0].Reason != auction.LossExchangeFilter || got.Notices[0].ReplaySafe != (tc.field != "reservation_ref") {
				t.Fatalf("unexpected rejection: %+v", got)
			}
		})
	}
}

func TestContextBidPinsRecipient(t *testing.T) {
	a, ac := bidder(t, 2, nil)
	b, bc := bidder(t, 2, nil)
	r := request()
	r.User = json.RawMessage("{")
	r.ContextBid = &auction.ContextBid{Endpoint: "a", URL: a.URL, Seat: "synthetic", Encode: func(id string, w, h int) ([]byte, error) {
		return json.Marshal(map[string]any{"id": id, "width": w, "height": h})
	}}
	e := engine()
	e.Run(t.Context(), manifestFor(endpoint("a", 1, a.URL), endpoint("b", 2, b.URL)), r)
	e.Run(t.Context(), manifestFor(endpoint("a", 1, b.URL), endpoint("b", 2, a.URL)), r)
	if ac.Load() != 1 || bc.Load() != 0 {
		t.Fatalf("dispatch count a=%d b=%d", ac.Load(), bc.Load())
	}
}
