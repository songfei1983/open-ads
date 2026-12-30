package quality

import (
	"context"
	"time"
)

// Banner represents self-reported Web telemetry. Only State and Reason come
// from the page. The synthetic receiver supplies both timestamps and evidence.
type Banner struct {
	State            State
	Reason           string
	Booked, Received time.Time
	Evidence         Ref
}

func (b Banner) Verify(_ context.Context, r Request) (Measurement, error) {
	end := b.Booked.Add(30 * time.Second)
	if b.Booked.IsZero() || b.Received.Before(b.Booked) || !b.Received.Before(end) {
		return Measurement{}, ErrInvalidMeasurement
	}
	return Measurement{Request: r, State: b.State, Reason: b.Reason, ObservedAt: b.Received.UTC(), ExpiresAt: end.UTC(), Evidence: b.Evidence}, nil
}

// Counts covers one policy and tenant. Measured includes all measurable
// impressions, whether or not a positive verdict followed.
type Counts struct{ Booked, Measured, Viewed uint64 }

func (c Counts) Rates() (viewability, measurement *float64) {
	if c.Viewed > c.Measured || c.Measured > c.Booked || c.Booked == 0 {
		return nil, nil
	}
	rate := float64(c.Measured) / float64(c.Booked)
	if c.Measured == 0 {
		return nil, &rate
	}
	visible := float64(c.Viewed) / float64(c.Measured)
	return &visible, &rate
}
