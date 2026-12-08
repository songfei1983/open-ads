package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/observability"
)

func TestResolveTracePreservesCancellationAndOnlyLogsSafeFields(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	ctx, trace := observability.WithResolveTrace(parent, "00000000-0000-4000-8000-000000000001")
	cancel()
	if ctx.Err() != context.Canceled {
		t.Fatal("trace lost cancellation")
	}
	finish := observability.MeasureResolve(ctx, observability.ResolveAdmit)
	finish()
	if trace.QueryID(observability.ResolvePublicationQuery) == trace.QueryID(observability.ResolveMembershipQuery) {
		t.Fatal("queries must have distinct IDs")
	}
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
	trace.Log(ctx, logger)
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["msg"] != "resolve phases" || record["admit_us"] == nil || record["publication_us"] != nil {
		t.Fatalf("unexpected trace fields: %v", record)
	}
	output.Reset()
	trace.Log(ctx, slog.New(slog.NewJSONHandler(&output, nil)))
	if output.Len() != 0 {
		t.Fatal("INFO logger must not emit traces")
	}
	_, invalid := observability.WithResolveTrace(parent, "private-subject-token")
	invalid.Log(parent, logger)
	observability.MeasureResolve(context.Background(), observability.ResolveAdmit)()
	if output.Len() != 0 || strings.Contains(output.String(), "private-subject-token") {
		t.Fatal("invalid IDs must not be logged")
	}
}
