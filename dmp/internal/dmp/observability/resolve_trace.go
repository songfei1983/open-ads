package observability

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

type resolveTraceKey struct{}

// ResolvePhase is a fixed diagnostic vocabulary; identifiers are never labels.
type ResolvePhase uint8

const (
	ResolveAdmit ResolvePhase = iota
	ResolvePublication
	ResolvePublicationQuery
	ResolveMembership
	ResolveMembershipQuery
	ResolveFinalize
)

var resolvePhaseNames = [...]string{"admit_us", "publication_us", "publication_query_us", "membership_us", "membership_query_us", "finalize_us"}

// ResolveTrace is owned by one synchronous request; it contains no input data.
type ResolveTrace struct {
	id      string
	started time.Time
	times   [6]time.Duration
	seen    [6]bool
}

// WithResolveTrace accepts only a canonical internal UUID, preserving deadlines.
func WithResolveTrace(ctx context.Context, internalID string) (context.Context, *ResolveTrace) {
	id, err := uuid.Parse(internalID)
	if err != nil || id.String() != internalID {
		return ctx, nil
	}
	t := &ResolveTrace{id: internalID, started: time.Now()}
	return context.WithValue(ctx, resolveTraceKey{}, t), t
}

// ResolveTraceFromContext returns nil when diagnostic logging is disabled.
func ResolveTraceFromContext(ctx context.Context) *ResolveTrace {
	t, _ := ctx.Value(resolveTraceKey{}).(*ResolveTrace)
	return t
}

// MeasureResolve records client-side elapsed time including waits and decoding.
func MeasureResolve(ctx context.Context, phase ResolvePhase) func() {
	t := ResolveTraceFromContext(ctx)
	if t == nil || int(phase) >= len(t.times) {
		return func() {}
	}
	t.seen[phase] = true
	started := time.Now()
	return func() { t.times[phase] += time.Since(started) }
}

// QueryID links a native query to this request without exposing the subject.
func (t *ResolveTrace) QueryID(phase ResolvePhase) string {
	if t == nil {
		return ""
	}
	switch phase {
	case ResolvePublicationQuery:
		return t.id + "-publication"
	case ResolveMembershipQuery:
		return t.id + "-membership"
	default:
		return ""
	}
}

// Log emits only whitelisted timings and internal IDs at DEBUG level.
func (t *ResolveTrace) Log(ctx context.Context, logger *slog.Logger) {
	if t == nil {
		return
	}
	attrs := []slog.Attr{slog.String("resolve_id", t.id), slog.Time("started_at", t.started.UTC()), slog.Int64("total_us", time.Since(t.started).Microseconds())}
	for phase, name := range resolvePhaseNames {
		if t.seen[phase] {
			attrs = append(attrs, slog.Int64(name, t.times[phase].Microseconds()))
		}
	}
	logger.LogAttrs(ctx, slog.LevelDebug, "resolve phases", attrs...)
}
