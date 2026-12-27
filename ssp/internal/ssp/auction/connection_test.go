package auction

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

type tracedTimeoutTransport struct{}

func (tracedTimeoutTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	trace := httptrace.ContextClientTrace(r.Context())
	trace.GotConn(httptrace.GotConnInfo{Reused: true})
	trace.WroteRequest(httptrace.WroteRequestInfo{})
	return nil, context.DeadlineExceeded
}

func TestBidderTimeoutRecordsTransportPhaseWithoutURL(t *testing.T) {
	var output bytes.Buffer
	engine := &Engine{Client: &http.Client{Transport: tracedTimeoutTransport{}}, Logger: slog.New(slog.NewJSONHandler(&output, nil))}
	result := engine.callBidder(context.Background(), snapshot.DSPEndpoint{
		ID: "safe-endpoint", BidURL: "https://dsp.test/bid?secret=private-token", TimeoutMS: 100,
	}, []byte(`{}`), Request{AuctionID: "safe-request"}, time.Now().Add(time.Second))
	if result.outcome != "timeout" {
		t.Fatalf("got %q, want timeout", result.outcome)
	}
	text := output.String()
	for _, forbidden := range []string{"private-token", "https://", "secret="} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("timeout log exposed %q", forbidden)
		}
	}
	for _, required := range []string{`"connection_reused":true`, `"first_byte_ns":0`, `"written_ns":`, "safe-request", "safe-endpoint"} {
		if !strings.Contains(text, required) {
			t.Fatalf("timeout log missing %q", required)
		}
	}
}

type bodyErrorTransport struct{ readErr error }

type responseTransport struct{ payload string }

func (t responseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(t.payload))}, nil
}

func BenchmarkCallBidderDecode(b *testing.B) {
	payload := `{"id":"auction","cur":"USD","seatbid":[{"bid":[{"id":"bid","impid":"1","price":4.200001,"crid":"creative","ext":{"reservation_ref":"` + strings.Repeat("a", 4096) + `"}}]}]}`
	engine := &Engine{Client: &http.Client{Transport: responseTransport{payload: payload}}}
	endpoint := snapshot.DSPEndpoint{BidURL: "https://dsp.test/bid", TimeoutMS: 100}
	b.ReportAllocs()
	for b.Loop() {
		result := engine.callBidder(context.Background(), endpoint, []byte(`{}`), Request{}, time.Now().Add(time.Second))
		if result.err != nil || result.response.SeatBid[0].Bid[0].Price.String() != "4.200001" {
			b.Fatal("failed to preserve bid response price")
		}
	}
}

func TestBidderPreservesDecimalPrice(t *testing.T) {
	for _, price := range []string{"4.200001", `"4.200001"`} {
		engine := &Engine{Client: &http.Client{Transport: responseTransport{
			payload: `{"id":"auction","seatbid":[{"bid":[{"price":` + price + `}]}]}`,
		}}}
		result := engine.callBidder(context.Background(), snapshot.DSPEndpoint{
			BidURL: "https://dsp.test/bid", TimeoutMS: 100,
		}, []byte(`{}`), Request{}, time.Now().Add(time.Second))
		if result.err != nil || result.response.SeatBid[0].Bid[0].Price.String() != "4.200001" {
			t.Fatalf("price %s did not retain precision: %v", price, result.err)
		}
	}
}

func (t bodyErrorTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(iotest.ErrReader(t.readErr))}, nil
}

func TestBidderClassifiesResponseBodyErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		readErr error
		outcome string
	}{
		{name: "deadline", readErr: context.DeadlineExceeded, outcome: "timeout"},
		{name: "truncated body", readErr: io.ErrUnexpectedEOF, outcome: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := &Engine{Client: &http.Client{Transport: bodyErrorTransport{readErr: tc.readErr}}}
			result := engine.callBidder(
				context.Background(),
				snapshot.DSPEndpoint{BidURL: "http://127.0.0.1/bid", TimeoutMS: 100},
				[]byte(`{}`),
				Request{},
				time.Now().Add(time.Second),
			)
			if result.err == nil || result.outcome != tc.outcome {
				t.Fatalf("response body error classified as %q, want %q", result.outcome, tc.outcome)
			}
		})
	}
}

func TestBidderConsumesChunkedBodyAndReusesTLSConnection(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		if _, err := fmt.Fprint(w, `{"id":"request","seatbid":[]}`); err != nil {
			t.Error(err)
		}
		w.(http.Flusher).Flush()
		time.Sleep(time.Millisecond)
		if _, err := fmt.Fprint(w, "\n"); err != nil {
			t.Error(err)
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.StartTLS()
	defer server.Close()
	engine := &Engine{Client: server.Client()}
	defer engine.Client.CloseIdleConnections()
	endpoint := snapshot.DSPEndpoint{BidURL: server.URL, TimeoutMS: 500}
	for range 10 {
		result := engine.callBidder(context.Background(), endpoint, []byte(`{}`), Request{}, time.Now().Add(time.Second))
		if result.err != nil {
			t.Fatal(result.err)
		}
	}
	if connections.Load() != 1 {
		t.Fatalf("opened %d TLS connections for 10 sequential bids, want 1", connections.Load())
	}
}

func TestBidderRejectsTrailingDocumentsAndOversizedBodies(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{name: "trailing document", body: `{"id":"request"} {}`},
		{name: "oversized whitespace", body: `{"id":"request"}` + strings.Repeat(" ", maxBidResponseBytes)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := fmt.Fprint(w, tc.body); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			engine := &Engine{Client: server.Client()}
			defer engine.Client.CloseIdleConnections()
			result := engine.callBidder(context.Background(), snapshot.DSPEndpoint{BidURL: server.URL, TimeoutMS: 500}, []byte(`{}`), Request{}, time.Now().Add(time.Second))
			if result.err == nil {
				t.Fatal("malformed protocol body accepted")
			}
		})
	}
}

func TestBidderSkipsUnusableParentBudget(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Millisecond)
	defer cancel()
	engine := &Engine{Client: &http.Client{Transport: responseTransport{payload: `{"id":"auction"}`}}}
	result := engine.callBidder(ctx, snapshot.DSPEndpoint{BidURL: "https://dsp.test/bid", TimeoutMS: 50}, []byte(`{}`), Request{}, time.Now().Add(time.Second))
	if result.outcome != "timeout" {
		t.Fatalf("unexpected late request: %s", result.outcome)
	}
}

func TestExpiredParentPreventsBidDispatch(t *testing.T) {
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("dispatched after deadline") }))
	defer server.Close()
	got := (&Engine{}).callBidder(ctx, snapshot.DSPEndpoint{BidURL: server.URL}, nil, Request{}, time.Now().Add(time.Second))
	if got.outcome != "timeout" || !errors.Is(got.err, context.DeadlineExceeded) {
		t.Fatalf("expired bid: %+v", got)
	}
}
