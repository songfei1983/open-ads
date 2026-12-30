//go:build qualitylive

package quality

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"
)

// WebStore serves one synthetic 300x250 inventory cohort, one fixed policy.
// The authenticated adapter derives key and property from a sealed impression.
type WebStore struct {
	DB    *sql.DB
	Scope Scope
}

var ErrConflict = errors.New("conflicting terminal observation")

func (s WebStore) Record(ctx context.Context, key [32]byte, state State, reason string, received time.Time) error {
	var id []byte
	var booked time.Time
	err := s.DB.QueryRowContext(ctx, `SELECT event_id,received_at FROM ssp_delivery_event
 WHERE tenant_id=? AND property_id=? AND source_event_key=? AND event_type='impression'`, s.Scope.Tenant[:], s.Scope.Property[:], key[:]).Scan(&id, &booked)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(append([]byte("synthetic/web/v1/"), key[:]...))
	req := Request{Scope: s.Scope, EventRef: Ref(id), MeasurementID: Ref(digest[:16]), PolicyVersion: 1, Format: "web_banner", Provider: "synthetic"}
	sample := Banner{State: state, Reason: reason, Booked: booked, Received: received, Evidence: req.MeasurementID}
	m, err := Verify(ctx, sample, req, received)
	if err != nil {
		return err
	}
	return s.save(ctx, m)
}

// A single row may progress from measurable to terminal once. Reading back
// the winning state makes retries deterministic without trusting affected rows.
func (s WebStore) save(ctx context.Context, m Measurement) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO synthetic_web_sample
 (tenant_id,property_id,event_ref,measurement_id,policy_version,observed_at,expires_at,state,reason)
 VALUES (?,?,?,?,?,?,?,?,?)
 ON DUPLICATE KEY UPDATE
 observed_at=IF(state='measurable' AND VALUES(state)<>'measurable',VALUES(observed_at),observed_at),
 reason=IF(state='measurable',VALUES(reason),reason),
 state=IF(state='measurable',VALUES(state),state)`,
		m.Scope.Tenant[:], m.Scope.Property[:], m.EventRef[:], m.MeasurementID[:], m.PolicyVersion, m.ObservedAt, m.ExpiresAt, m.State, m.Reason)
	if err != nil {
		return err
	}
	var state State
	var reason string
	err = s.DB.QueryRowContext(ctx, `SELECT state,reason FROM synthetic_web_sample
 WHERE tenant_id=? AND property_id=? AND event_ref=? AND measurement_id=? AND policy_version=?`,
		m.Scope.Tenant[:], m.Scope.Property[:], m.EventRef[:], m.MeasurementID[:], m.PolicyVersion).Scan(&state, &reason)
	if err != nil {
		return err
	}
	if state != m.State || reason != m.Reason {
		return ErrConflict
	}
	return nil
}

func (s WebStore) Report(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*),
 COUNT(IF(q.state IN ('measurable','viewable','not_viewable'),1,NULL)),
 COUNT(IF(q.state='viewable',1,NULL))
 FROM ssp_delivery_event e LEFT JOIN synthetic_web_sample q
 ON q.tenant_id=e.tenant_id AND q.property_id=e.property_id AND q.event_ref=e.event_id AND q.policy_version=1
 WHERE e.tenant_id=? AND e.property_id=? AND e.event_type='impression'`, s.Scope.Tenant[:], s.Scope.Property[:]).Scan(&c.Booked, &c.Measured, &c.Viewed)
	return c, err
}
