package telemetry

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDoRecordsClientError(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	oldProvider := otel.GetTracerProvider()
	oldSettings := settings.Load()
	t.Cleanup(func() {
		settings.Store(oldSettings)
		otel.SetTracerProvider(oldProvider)
		stopTestProvider(t, provider)
	})
	otel.SetTracerProvider(provider)
	settings.Store(&options{enabled: true, http: true, business: true, summary: true})

	ctx, parent := otel.Tracer("test").Start(context.Background(), "ssp.dsp.exchange")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://dsp.invalid/secret-path?token=hidden", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	})}
	if resp, err := Do(client, req, "ssp.dsp.bid"); err == nil {
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("Do returned nil error")
	}
	parent.End()

	var clientSpan sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if span.Name() == "ssp.dsp.bid" {
			clientSpan = span
			break
		}
	}
	if clientSpan == nil {
		t.Fatal("missing ssp.dsp.bid span")
	}
	checkClientError(t, clientSpan)
}
func checkClientError(t *testing.T, clientSpan sdktrace.ReadOnlySpan) {
	t.Helper()
	status := clientSpan.Status()
	if status.Code != codes.Error {
		t.Fatalf("status code = %v, want Error", status.Code)
	}
	if status.Description != "request failed: dial tcp: connection refused" {
		t.Fatalf("status description = %q", status.Description)
	}
	if strings.Contains(status.Description, "dsp.invalid") {
		t.Fatal("client span status leaked the request URL")
	}
	attrs := map[string]string{}
	for _, attr := range clientSpan.Attributes() {
		attrs[string(attr.Key)] = attr.Value.String()
	}
	if attrs["error.type"] != "*net.OpError" {
		t.Fatalf("error.type = %q", attrs["error.type"])
	}
	if attrs["error.message"] != "dial tcp: connection refused" {
		t.Fatalf("error.message = %q", attrs["error.message"])
	}
	foundException := false
	for _, event := range clientSpan.Events() {
		if event.Name != "exception" {
			continue
		}
		for _, attr := range event.Attributes {
			if string(attr.Key) == "exception.message" && attr.Value.AsString() == "dial tcp: connection refused" {
				foundException = true
			}
		}
	}
	if !foundException {
		t.Fatal("missing exception event with transport error message")
	}
}
