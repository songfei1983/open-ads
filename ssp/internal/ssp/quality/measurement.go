package quality

import (
	"context"
	"errors"
	"time"
)

type State string

const (
	Measurable   State = "measurable"
	Viewable     State = "viewable"
	NotViewable  State = "not_viewable"
	Unmeasurable State = "unmeasurable"
)

type Request struct {
	Scope                   Scope
	MeasurementID, EventRef Ref
	Format, Provider        string
	PolicyVersion           uint64
}

type Measurement struct {
	Request
	State                 State
	ObservedAt, ExpiresAt time.Time
	Reason                string
	Evidence              Ref
}

type VerificationProvider interface {
	Verify(context.Context, Request) (Measurement, error)
}

var ErrInvalidMeasurement = errors.New("invalid Web Banner observation")

func (r Request) valid() bool {
	return r.Scope.valid() && r.MeasurementID != (Ref{}) && r.EventRef != (Ref{}) && r.PolicyVersion != 0 && r.Format == "web_banner" && r.Provider == "synthetic"
}

// Verify only accepts synthetic observations, bound to the caller's full scope.
// A measurement is never proof of billing or a consent decision.
func Verify(ctx context.Context, p VerificationProvider, r Request, now time.Time) (Measurement, error) {
	if p == nil || !r.valid() || ctx.Err() != nil {
		return Measurement{}, ErrInvalidMeasurement
	}
	m, err := p.Verify(ctx, r)
	if err != nil || ctx.Err() != nil || m.Request != r || m.Evidence == (Ref{}) || m.ObservedAt.IsZero() || m.ObservedAt.After(now) || !now.Before(m.ExpiresAt) || m.ExpiresAt.Sub(m.ObservedAt) > maxAge {
		return Measurement{}, ErrInvalidMeasurement
	}
	if !m.validReason() {
		return Measurement{}, ErrInvalidMeasurement
	}
	return m, nil
}

func (m Measurement) validReason() bool {
	switch m.State {
	case Unmeasurable:
		switch m.Reason {
		case "cross_origin", "observer_unavailable", "hidden", "unsupported_size", "unknown":
			return true
		}
	case Measurable, Viewable, NotViewable:
		return m.Reason == "sample"
	}
	return false
}
