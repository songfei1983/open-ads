package auction

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

type bodyErrorTransport struct{ readErr error }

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
		fmt.Fprint(w, `{"id":"request","seatbid":[]}`)
		w.(http.Flusher).Flush()
		time.Sleep(time.Millisecond)
		fmt.Fprint(w, "\n")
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
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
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
