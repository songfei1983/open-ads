// Package telemetry provides optional, batched request tracing for Open Ads.
package telemetry

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/felixge/httpsnoop"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type options struct{ enabled, http, storage, business, summary, payload bool }

var settings atomic.Pointer[options]
var browserProvider atomic.Pointer[sdktrace.TracerProvider]

// serviceResource describes the process once at startup. Infrastructure metadata
// can also be supplied through the standard OTEL_RESOURCE_ATTRIBUTES variable.
func serviceResource(ctx context.Context, service string) (*resource.Resource, error) {
	base, err := resource.New(ctx, resource.WithFromEnv(), resource.WithTelemetrySDK())
	if err != nil {
		return nil, err
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x86_64"
	} else if arch == "386" {
		arch = "x86"
	}
	attrs := []attribute.KeyValue{
		attribute.String("service.name", service),
		attribute.String("service.namespace", "open-ads"),
		attribute.String("os.type", runtime.GOOS),
		attribute.String("host.arch", arch),
		attribute.String("process.runtime.name", "go"),
		attribute.String("process.runtime.version", runtime.Version()),
		attribute.String("process.runtime.description", "Go "+runtime.Version()),
		attribute.Int("process.pid", os.Getpid()),
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		attrs = append(attrs, attribute.String("host.name", host), attribute.String("service.instance.id", host))
	}
	if env := os.Getenv("DEPLOYMENT_ENVIRONMENT"); env != "" {
		attrs = append(attrs, attribute.String("deployment.environment.name", env))
	}
	if infra := os.Getenv("INFRASTRUCTURE_TYPE"); infra != "" {
		attrs = append(attrs, attribute.String("openads.infrastructure.type", infra))
	}
	return resource.Merge(base, resource.NewSchemaless(attrs...))
}

type browserIDsKey struct{}
type browserIDs struct {
	trace trace.TraceID
	span  trace.SpanID
}
type browserIDGenerator struct{}

func (browserIDGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	if ids, ok := ctx.Value(browserIDsKey{}).(browserIDs); ok {
		return ids.trace, ids.span
	}
	var tid trace.TraceID
	var sid trace.SpanID
	_, _ = rand.Read(tid[:])
	_, _ = rand.Read(sid[:])
	return tid, sid
}

func (browserIDGenerator) NewSpanID(_ context.Context, _ trace.TraceID) trace.SpanID {
	var sid trace.SpanID
	_, _ = rand.Read(sid[:])
	return sid
}

// Init configures tracing once at process startup. Disabled by default.
func Init(ctx context.Context, service string) (func(context.Context) error, error) {
	flag := func(key string) (bool, error) {
		value := os.Getenv(key)
		if value == "" {
			return false, nil
		}
		b, err := strconv.ParseBool(value)
		if err != nil {
			return false, fmt.Errorf("%s must be a boolean", key)
		}
		return b, nil
	}
	keys := []string{"OTEL_ENABLED", "TRACE_HTTP_DETAIL", "TRACE_STORAGE_DETAIL", "TRACE_BUSINESS_DETAIL", "TRACE_PAYLOAD_SUMMARY", "TRACE_PAYLOAD_DETAIL"}
	values := make([]bool, len(keys))
	for i, key := range keys {
		b, err := flag(key)
		if err != nil {
			return nil, err
		}
		values[i] = b
	}
	o := &options{values[0], values[1], values[2], values[3], values[4], values[5]}
	if !o.enabled {
		settings.Store(o)
		return func(context.Context) error { return nil }, nil
	}
	ratio := 0.01
	if s := os.Getenv("OTEL_TRACES_SAMPLER_ARG"); s != "" {
		n, err := strconv.ParseFloat(s, 64)
		if err != nil || !(n >= 0 && n <= 1) {
			return nil, fmt.Errorf("OTEL_TRACES_SAMPLER_ARG must be between 0 and 1")
		}
		ratio = n
	}
	exporter, err := otlptracegrpc.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("initialize OTLP exporter: %w", err)
	}
	res, err := serviceResource(ctx, service)
	if err != nil {
		_ = exporter.Shutdown(ctx)
		return nil, fmt.Errorf("initialize trace resource: %w", err)
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(ratio))),
		sdktrace.WithBatcher(exporter, sdktrace.WithMaxQueueSize(2048), sdktrace.WithMaxExportBatchSize(256)),
	)
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	var browser *sdktrace.TracerProvider
	if service == "open-ads-ssp" {
		exp, err := otlptracegrpc.New(ctx)
		if err != nil {
			_ = provider.Shutdown(ctx)
			return nil, fmt.Errorf("initialize browser trace exporter: %w", err)
		}
		browser = sdktrace.NewTracerProvider(
			sdktrace.WithResource(resource.NewSchemaless(attribute.String("service.name", "open-ads-web-sdk"))),
			sdktrace.WithIDGenerator(browserIDGenerator{}), sdktrace.WithSampler(sdktrace.AlwaysSample()),
			sdktrace.WithBatcher(exp, sdktrace.WithMaxQueueSize(2048)))
		browserProvider.Store(browser)
	}
	settings.Store(o)
	return func(ctx context.Context) error {
		if browser != nil {
			browserProvider.Store(nil)
			_ = browser.Shutdown(ctx)
		}
		return provider.Shutdown(ctx)
	}, nil
}

// RecordBrowserSpan exports the SDK's completed request span with the IDs
// propagated on the corresponding ad request.
func RecordBrowserSpan(parent string, startMS, endMS float64, status int) bool {
	provider := browserProvider.Load()
	if provider == nil || !enabled() || startMS <= 0 || endMS < startMS ||
		endMS-startMS > 120000 || time.Since(time.UnixMilli(int64(endMS))).Abs() > 10*time.Minute {
		return false
	}
	ctx := propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{"traceparent": parent})
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() || !sc.IsSampled() {
		return false
	}
	ctx = context.WithValue(context.Background(), browserIDsKey{}, browserIDs{sc.TraceID(), sc.SpanID()})
	_, span := provider.Tracer("open-ads/web-sdk").Start(ctx, "sdk.requestAd", trace.WithNewRoot(),
		trace.WithSpanKind(trace.SpanKindClient), trace.WithTimestamp(time.UnixMilli(int64(startMS))))
	if status > 0 {
		span.SetAttributes(attribute.Int("http.response.status_code", status))
	}
	span.End(trace.WithTimestamp(time.UnixMilli(int64(endMS))))
	return true
}

func enabled() bool { o := settings.Load(); return o != nil && o.enabled }

// LogHandler correlates context-aware logs with the active span.
type LogHandler struct{ slog.Handler }

func (h LogHandler) Handle(ctx context.Context, record slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		record.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, record)
}

func (h LogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return LogHandler{h.Handler.WithAttrs(attrs)}
}

func (h LogHandler) WithGroup(name string) slog.Handler {
	return LogHandler{h.Handler.WithGroup(name)}
}

// Summary adds a bounded set of caller-selected business fields to the
// current span only when summary collection is enabled.
func Summary(ctx context.Context, attrs ...attribute.KeyValue) {
	o := settings.Load()
	if o == nil || !o.enabled || !o.summary {
		return
	}
	trace.SpanFromContext(ctx).SetAttributes(attrs...)
}

// PayloadEnabled reports whether bounded, explicitly selected debug fields may
// be attached to spans.
func PayloadEnabled() bool {
	o := settings.Load()
	return o != nil && o.enabled && o.payload
}

// Payload records a caller-selected business projection. Callers must exclude
// credentials, tokens, user identifiers, URLs and creative markup.
func Payload(ctx context.Context, direction string, value any) {
	if !PayloadEnabled() || !trace.SpanContextFromContext(ctx).IsValid() {
		return
	}
	data, err := json.Marshal(value)
	if err != nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	if len(data) > 4096 {
		span.SetAttributes(attribute.Bool("payload."+direction+".omitted", true))
		return
	}
	span.SetAttributes(attribute.String("payload."+direction, string(data)))
}

// Stage starts an optional business or storage span. Names must be fixed operation names.
func Stage(ctx context.Context, kind, name string) (context.Context, func()) {
	o := settings.Load()
	if o == nil || !o.enabled || !trace.SpanContextFromContext(ctx).IsValid() ||
		(kind == "storage" && !o.storage) || (kind == "business" && !o.business) {
		return ctx, func() {}
	}
	ctx, span := otel.Tracer("open-ads").Start(ctx, name)
	return ctx, func() { span.End() }
}

// Background starts a trace for a discrete asynchronous operation. Periodic
// polling does not create traces unless it actually delivers an event.
func Background(ctx context.Context, name string) (context.Context, func()) {
	o := settings.Load()
	if o == nil || !o.enabled || !o.business {
		return ctx, func() {}
	}
	ctx, span := otel.Tracer("open-ads").Start(ctx, name, trace.WithNewRoot())
	return ctx, func() { span.End() }
}

// Server wraps the complete HTTP middleware chain. Route names come from ServeMux patterns.
func Server(next http.Handler) http.Handler {
	if !enabled() {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sdk/v1/traces" || (r.Method == http.MethodOptions && r.URL.Path == "/sdk/v1/ad-requests") {
			next.ServeHTTP(w, r)
			return
		}
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		if r.URL.Path == "/sdk/v1/ad-requests" && !trace.SpanContextFromContext(ctx).IsValid() {
			ctx = propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": r.URL.Query().Get("traceparent")})
		}
		ctx, span := otel.Tracer("open-ads/http").Start(ctx, r.Method, trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("http.request.method", r.Method)))
		defer span.End()
		req := r.WithContext(ctx)
		metrics := httpsnoop.CaptureMetrics(next, w, req)
		span.SetAttributes(attribute.Int("http.response.status_code", metrics.Code))
		if o := settings.Load(); o != nil && o.http {
			span.SetAttributes(attribute.Int64("http.server.duration_ns", metrics.Duration.Nanoseconds()))
		}
		if o := settings.Load(); o != nil && o.summary {
			span.SetAttributes(attribute.Int64("http.request.body.size", r.ContentLength), attribute.Int64("http.response.body.size", metrics.Written))
		}
		if metrics.Code >= 500 {
			span.SetStatus(codes.Error, "server error")
		}
	})
}

// Route wraps the mux inside the middleware chain, where ServeMux populates
// Pattern on the same request even if outer middleware derives a context.
func Route(mux http.Handler) http.Handler {
	if !enabled() {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		span := trace.SpanFromContext(r.Context())
		span.SetName(route)
		span.SetAttributes(attribute.String("http.route", route))
	})
}

// Do propagates the active trace through an existing HTTP client. The span ends
// when the response body is closed, so it includes response consumption.
func Do(client *http.Client, req *http.Request, operation string) (*http.Response, error) {
	if !enabled() || !trace.SpanContextFromContext(req.Context()).IsValid() {
		return client.Do(req)
	}
	ctx, span := otel.Tracer("open-ads/http").Start(req.Context(), operation, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("http.request.method", req.Method)))
	cloned := req.Clone(ctx)
	if o := settings.Load(); o != nil && o.http {
		start := time.Now()
		var dns, connect, firstByte atomic.Int64
		events := &httptrace.ClientTrace{
			DNSDone:              func(httptrace.DNSDoneInfo) { dns.CompareAndSwap(0, time.Since(start).Nanoseconds()) },
			ConnectDone:          func(_, _ string, _ error) { connect.CompareAndSwap(0, time.Since(start).Nanoseconds()) },
			GotFirstResponseByte: func() { firstByte.CompareAndSwap(0, time.Since(start).Nanoseconds()) },
		}
		cloned = cloned.WithContext(httptrace.WithClientTrace(cloned.Context(), events))
		defer func() {
			for key, value := range map[string]int64{
				"http.dns_done_offset_ns":     dns.Load(),
				"http.connect_done_offset_ns": connect.Load(),
				"http.first_byte_offset_ns":   firstByte.Load(),
			} {
				if value > 0 {
					span.SetAttributes(attribute.Int64(key, value))
				}
			}
		}()
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(cloned.Header))
	response, err := client.Do(cloned)
	if err != nil {
		span.SetStatus(codes.Error, "request failed")
		span.End()
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", response.StatusCode))
	if o := settings.Load(); o != nil && o.summary {
		span.SetAttributes(attribute.Int64("http.request.body.size", req.ContentLength),
			attribute.Int64("http.response.body.size", response.ContentLength))
	}
	if response.StatusCode >= 500 {
		span.SetStatus(codes.Error, "server error")
	}
	response.Body = &spanBody{ReadCloser: response.Body, span: span}
	return response, nil
}

type spanBody struct {
	io.ReadCloser
	span trace.Span
}

func (b *spanBody) Close() error { err := b.ReadCloser.Close(); b.span.End(); return err }

// Valkey wraps a command without recording its arguments.
func Valkey(ctx context.Context, command string) (context.Context, func()) {
	o := settings.Load()
	if o == nil || !o.enabled || !o.storage || !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, func() {}
	}
	command = strings.ToUpper(command)
	switch command {
	case "GET", "SET", "HGET", "HSET", "EVAL", "DEL", "EXPIRE", "PEXPIREAT", "ZADD", "ZRANGE", "ZREMRANGEBYSCORE":
	default:
		command = "OTHER"
	}
	ctx, span := otel.Tracer("open-ads/storage").Start(ctx, "valkey."+command,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("db.system.name", "redis"), attribute.String("db.operation.name", command)))
	return ctx, func() { span.End() }
}

// ShutdownTimeout is the maximum time reserved for flushing telemetry at exit.
const ShutdownTimeout = 3 * time.Second
