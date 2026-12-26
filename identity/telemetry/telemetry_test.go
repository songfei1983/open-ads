package telemetry

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestServiceResourceIncludesRuntime(t *testing.T) {
	t.Setenv("DEPLOYMENT_ENVIRONMENT", "test")
	t.Setenv("INFRASTRUCTURE_TYPE", "compose")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "cloud.region=test-region")
	res, err := serviceResource(context.Background(), "open-ads-ssp")
	if err != nil {
		t.Fatal(err)
	}
	attrs := make(map[string]string)
	for _, a := range res.Attributes() {
		attrs[string(a.Key)] = a.Value.String()
	}
	for key, want := range map[string]string{
		"service.name": "open-ads-ssp", "os.type": runtime.GOOS,
		"process.runtime.version": runtime.Version(), "deployment.environment.name": "test",
		"openads.infrastructure.type": "compose", "cloud.region": "test-region",
	} {
		if attrs[key] != want {
			t.Errorf("%s = %q, want %q", key, attrs[key], want)
		}
	}
}

func TestRequestPropagation(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	oldProvider, oldProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	oldSettings := settings.Load()
	t.Cleanup(func() {
		settings.Store(oldSettings)
		otel.SetTracerProvider(oldProvider)
		otel.SetTextMapPropagator(oldProp)
		stopTestProvider(t, provider)
	})
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	settings.Store(&options{enabled: true, business: true, storage: true, summary: true})
	downstreamMux := http.NewServeMux()
	downstreamMux.HandleFunc("POST /bid", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	downstream := httptest.NewServer(Server(Route(downstreamMux)))
	defer downstream.Close()
	upstreamMux := http.NewServeMux()
	upstreamMux.HandleFunc("GET /auction", func(w http.ResponseWriter, r *http.Request) {
		ctx, finish := Stage(r.Context(), "business", "auction")
		defer finish()
		req, err := http.NewRequestWithContext(ctx, "POST", downstream.URL+"/bid", nil)
		if err != nil {
			t.Error(err)
			return
		}
		res, err := Do(downstream.Client(), req, "bid")
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := io.Copy(io.Discard, res.Body); err != nil {
			t.Error(err)
		}
		if closeErr := res.Body.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		w.WriteHeader(200)
	})
	upstream := httptest.NewServer(Server(Route(upstreamMux)))
	defer upstream.Close()
	res, err := upstream.Client().Do(getRequest(t, upstream.URL+"/auction"))
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := res.Body.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	checkRequestSpans(t, recorder)
}

func TestConfigAndDisabled(t *testing.T) {
	old := settings.Load()
	t.Cleanup(func() { settings.Store(old) })
	t.Setenv("OTEL_ENABLED", "false")
	for _, key := range []string{"TRACE_HTTP_DETAIL", "TRACE_STORAGE_DETAIL", "TRACE_BUSINESS_DETAIL", "TRACE_PAYLOAD_SUMMARY"} {
		t.Setenv(key, "false")
	}
	stop, err := Init(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if enabled() {
		t.Fatal("tracing should be disabled")
	}
	t.Setenv("OTEL_ENABLED", "invalid")
	if _, err := Init(context.Background(), "test"); err == nil {
		t.Fatal("invalid flag accepted")
	}
}

func TestLogCorrelation(t *testing.T) {
	provider := sdktrace.NewTracerProvider()
	defer stopTestProvider(t, provider)
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	defer span.End()
	var output bytes.Buffer
	logger := slog.New(LogHandler{Handler: slog.NewJSONHandler(&output, nil)}).With("service", "test")
	logger.InfoContext(ctx, "request handled")
	for _, id := range []string{span.SpanContext().TraceID().String(), span.SpanContext().SpanID().String()} {
		if !strings.Contains(output.String(), id) {
			t.Errorf("missing correlation ID %s", id)
		}
	}
}

func TestBrowserSpanKeepsPropagatedIDs(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithIDGenerator(browserIDGenerator{}),
		sdktrace.WithSpanProcessor(recorder), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	oldSettings, oldBrowser := settings.Load(), browserProvider.Load()
	settings.Store(&options{enabled: true})
	browserProvider.Store(provider)
	t.Cleanup(func() {
		settings.Store(oldSettings)
		browserProvider.Store(oldBrowser)
		stopTestProvider(t, provider)
	})
	parent := "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01"
	now := float64(time.Now().UnixMilli())
	if RecordBrowserSpan(parent, now-10, now, 200) {
		t.Fatal("unregistered browser span accepted")
	}
	registerBrowserParent(t, parent)
	// An invalid traceparent must not consume a registered ID inherited from HTTP.
	incoming := propagation.TraceContext{}.Extract(t.Context(), propagation.MapCarrier{"traceparent": parent})
	if RecordBrowserSpanContext(incoming, "invalid", now-10, now, 200) {
		t.Fatal("invalid browser parent reused the HTTP span")
	}
	wrongSpan := "00-0123456789abcdef0123456789abcdef-ffffffffffffffff-01"
	if RecordBrowserSpan(wrongSpan, now-10, now, 200) {
		t.Fatal("browser span with wrong parent span ID accepted")
	}
	if !RecordBrowserSpan(parent, now-10, now, 200) {
		t.Fatal("browser span rejected")
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].SpanContext().TraceID().String() != "0123456789abcdef0123456789abcdef" ||
		spans[0].SpanContext().SpanID().String() != "0123456789abcdef" {
		t.Fatal("browser span IDs differ from propagated context")
	}
	if RecordBrowserSpan(parent, now-10, now, 200) {
		t.Fatal("replayed browser span accepted")
	}
}

func registerBrowserParent(t *testing.T, parent string) {
	t.Helper()
	ctx := propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{"traceparent": parent})
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() || !sc.IsSampled() {
		t.Fatal("invalid test traceparent")
	}
	ctx = context.WithValue(ctx, browserOriginKey{}, browserOrigin{trace: sc.TraceID(), span: sc.SpanID()})
	RegisterBrowserTrace(ctx)
}

func TestBrowserRootSamplingIsServerControlled(t *testing.T) {
	oldProvider, oldProp, oldSettings, oldBrowser := otel.GetTracerProvider(), otel.GetTextMapPropagator(), settings.Load(), browserProvider.Load()
	t.Cleanup(func() {
		settings.Store(oldSettings)
		browserProvider.Store(oldBrowser)
		otel.SetTracerProvider(oldProvider)
		otel.SetTextMapPropagator(oldProp)
	})
	otel.SetTextMapPropagator(propagation.TraceContext{})
	settings.Store(&options{enabled: true})
	for _, tc := range []struct {
		name            string
		ratio           float64
		browser         bool
		wantSampled     bool
		wantBrowserSpan bool
		traceID         string
	}{
		{"browser root is dropped at zero ratio", 0, true, false, false, "11111111111111111111111111111111"},
		{"browser root is sampled at full ratio", 1, true, true, true, "22222222222222222222222222222222"},
		{"remote sampled parent is still inherited", 0, false, true, false, "33333333333333333333333333333333"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder), sdktrace.WithSampler(newSampler(tc.ratio)))
			otel.SetTracerProvider(provider)
			t.Cleanup(func() { stopTestProvider(t, provider) })

			browserRecorder := tracetest.NewSpanRecorder()
			browser := sdktrace.NewTracerProvider(sdktrace.WithIDGenerator(browserIDGenerator{}),
				sdktrace.WithSpanProcessor(browserRecorder), sdktrace.WithSampler(sdktrace.AlwaysSample()))
			browserProvider.Store(browser)
			t.Cleanup(func() { stopTestProvider(t, browser) })

			parent := "00-" + tc.traceID + "-0123456789abcdef-01"
			sampled := sampleBrowserRequest(t, parent, tc.browser)
			if sampled != tc.wantSampled {
				t.Fatalf("server sampled = %v, want %v", sampled, tc.wantSampled)
			}
			wantRecorded := 0
			if tc.wantSampled {
				wantRecorded = 1
			}
			if got := len(recorder.Ended()); got != wantRecorded {
				t.Fatalf("recorded server spans = %d, want %d", got, wantRecorded)
			}
			now := float64(time.Now().UnixMilli())
			if got := RecordBrowserSpan(parent, now-10, now, 204); got != tc.wantBrowserSpan {
				t.Fatalf("browser span accepted = %v, want %v", got, tc.wantBrowserSpan)
			}
			wantBrowserRecorded := 0
			if tc.wantBrowserSpan {
				wantBrowserRecorded = 1
			}
			if got := len(browserRecorder.Ended()); got != wantBrowserRecorded {
				t.Fatalf("recorded browser spans = %d, want %d", got, wantBrowserRecorded)
			}
		})
	}
}

func TestBackgroundFollowsAnyDetailSwitch(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	oldProvider, oldSettings := otel.GetTracerProvider(), settings.Load()
	t.Cleanup(func() {
		settings.Store(oldSettings)
		otel.SetTracerProvider(oldProvider)
		stopTestProvider(t, provider)
	})
	otel.SetTracerProvider(provider)
	for _, tc := range []struct {
		name string
		o    options
		want bool
	}{
		{"business", options{enabled: true, business: true}, true},
		{"http", options{enabled: true, http: true}, true},
		{"storage", options{enabled: true, storage: true}, true},
		{"no detail", options{enabled: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings.Store(&tc.o)
			before := len(recorder.Ended())
			ctx, finish := Background(context.Background(), "outbox.deliver")
			if got := trace.SpanContextFromContext(ctx).IsValid(); got != tc.want {
				t.Fatalf("background trace valid = %v, want %v", got, tc.want)
			}
			finish()
			want := 0
			if tc.want {
				want = 1
			}
			if got := len(recorder.Ended()) - before; got != want {
				t.Fatalf("background spans = %d, want %d", got, want)
			}
		})
	}
}

func TestPayloadOptInAndLimit(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	old := settings.Load()
	t.Cleanup(func() { settings.Store(old); stopTestProvider(t, provider) })
	ctx, span := provider.Tracer("test").Start(context.Background(), "payload")
	settings.Store(&options{enabled: true})
	Payload(ctx, "disabled", map[string]any{"value": 1})
	settings.Store(&options{enabled: true, payload: true})
	Payload(ctx, "request", map[string]any{"width": 728})
	Payload(ctx, "large", strings.Repeat("x", 4097))
	span.End()
	attrs := make(map[string]string)
	for _, attr := range recorder.Ended()[0].Attributes() {
		attrs[string(attr.Key)] = attr.Value.String()
	}
	if _, ok := attrs["payload.disabled"]; ok {
		t.Fatal("disabled payload recorded")
	}
	if attrs["payload.request"] != `{"width":728}` || attrs["payload.large.omitted"] != "true" {
		t.Fatalf("unexpected payload attributes: %v", attrs)
	}
}

// TestJaegerExport verifies the real Collector-to-Jaeger pipeline when opted in.
func TestJaegerExport(t *testing.T) {
	url := os.Getenv("OTEL_TEST_JAEGER_URL")
	if url == "" {
		t.Skip("set OTEL_TEST_JAEGER_URL for local pipeline verification")
	}
	t.Setenv("OTEL_ENABLED", "true")
	t.Setenv("OTEL_TRACES_SAMPLER_ARG", "1")
	stop, err := Init(context.Background(), "open-ads-telemetry-test")
	if err != nil {
		t.Fatal(err)
	}
	_, span := otel.Tracer("test").Start(context.Background(), "pipeline-verification")
	traceID := span.SpanContext().TraceID().String()
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := stop(ctx); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		res, err := client.Do(getRequest(t, url+"/api/v3/traces/"+traceID))
		if err == nil {
			body, readErr := io.ReadAll(res.Body)
			if closeErr := res.Body.Close(); closeErr != nil {
				t.Error(closeErr)
			}
			if readErr == nil && res.StatusCode == 200 && bytes.Contains(body, []byte("pipeline-verification")) {
				return
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("trace did not appear in Jaeger")
}

func sampleBrowserRequest(t *testing.T, parent string, browser bool) bool {
	t.Helper()
	var sampled bool
	mux := http.NewServeMux()
	mux.HandleFunc("POST /sdk/v1/ad-requests", func(w http.ResponseWriter, r *http.Request) {
		sampled = trace.SpanContextFromContext(r.Context()).IsSampled()
		RegisterBrowserTrace(r.Context())
		w.WriteHeader(http.StatusNoContent)
	})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://example.test/sdk/v1/ad-requests", nil)
	if browser {
		req.URL.RawQuery = "traceparent=" + parent
	} else {
		req.Header.Set("traceparent", parent)
	}
	Server(Route(mux)).ServeHTTP(httptest.NewRecorder(), req)

	return sampled
}
func stopTestProvider(t *testing.T, provider *sdktrace.TracerProvider) {
	t.Helper()
	if err := provider.Shutdown(context.Background()); err != nil {
		t.Error(err)
	}
}
func getRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func checkRequestSpans(t *testing.T, recorder *tracetest.SpanRecorder) {
	t.Helper()
	spans := recorder.Ended()
	if len(spans) != 4 {
		t.Fatalf("got %d spans, want 4", len(spans))
	}
	traceID := spans[0].SpanContext().TraceID()
	names := map[string]bool{}
	for _, span := range spans {
		names[span.Name()] = true
		if span.SpanContext().TraceID() != traceID {
			t.Fatal("trace split across requests")
		}
	}
	for _, name := range []string{"GET /auction", "auction", "bid", "POST /bid"} {
		if !names[name] {
			t.Errorf("missing span %s", name)
		}
	}
}
