// Package quality produces shadow findings for synthetic Web Banner events.
// Results never grant authorization or alter serving, billing or the ledger.
package quality

import (
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
)

type Ref [16]byte
type Scope struct{ Tenant, Property Ref }

func (s Scope) valid() bool { return s.Tenant != (Ref{}) && s.Property != (Ref{}) }

type Outcome string

const (
	Allow   Outcome = "allow"
	Review  Outcome = "review"
	Block   Outcome = "block"
	Unknown Outcome = "unknown"
)

type Offline uint8

const (
	AbnormalRepeat Offline = 1 << iota
	Frequency
	CrossSource
	DeviceDeclaration
)

// Event comes from a trusted consumer after authorization and ledger deduplication.
// Offline flags are precomputed context-only indicators, never raw device data.
type Event struct {
	Scope                   Scope
	EventRef, Evidence      Ref
	ObservedAt              time.Time
	Status                  string
	KnownBot, ProtocolFault bool
	Offline                 Offline
	Supply                  schain.Report
}

type Decision struct {
	Scope                 Scope
	EventRef, Evidence    Ref
	ObservedAt, ExpiresAt time.Time
	Version               uint64
	Outcome               Outcome
	Reason                string
	Duplicate             bool
	GIVT, SIVT            []string
	Supply                Finding
}

type QualityEvaluator interface {
	Evaluate(Event, time.Time) Decision
}
type Shadow struct {
	Version uint64
	Supply  SupplyCache
}

const maxAge = 5 * time.Minute

func (s Shadow) Evaluate(e Event, now time.Time) Decision {
	d := Decision{Scope: e.Scope, EventRef: e.EventRef, Version: s.Version, Outcome: Unknown, Reason: "invalid", Supply: Finding{State: Unverified}}
	if !e.Scope.valid() || e.EventRef == (Ref{}) || s.Version == 0 {
		return d
	}
	if e.Status == "duplicate" {
		d.Duplicate = true
		d.Reason = "replay"
		return d
	}
	if e.Status != "accepted" || e.Evidence == (Ref{}) || e.Offline & ^(AbnormalRepeat|Frequency|CrossSource|DeviceDeclaration) != 0 {
		return d
	}
	end := e.ObservedAt.Add(maxAge)
	if e.ObservedAt.IsZero() || now.Before(e.ObservedAt) || !now.Before(end) {
		return d
	}
	d.Evidence = e.Evidence
	d.ObservedAt = e.ObservedAt.UTC()
	d.ExpiresAt = end.UTC()
	if s.Supply != nil {
		f := s.Supply.Check(e.Scope, e.Supply, now)
		if f.valid(e.Scope, now) {
			d.Supply = f
			if f.ExpiresAt.Before(end) {
				d.ExpiresAt = f.ExpiresAt.UTC()
			}
		}
	}
	d.classify(e)
	return d
}

func (d *Decision) classify(e Event) {
	if e.KnownBot {
		d.GIVT = append(d.GIVT, "known_bot")
	}
	if e.ProtocolFault {
		d.GIVT = append(d.GIVT, "protocol")
	}
	if d.Supply.State == Unauthorized {
		d.GIVT = append(d.GIVT, "seller")
	}
	for i, name := range [...]string{"abnormal_repeat", "frequency", "cross_source", "device_declaration"} {
		if e.Offline&(1<<i) != 0 {
			d.SIVT = append(d.SIVT, name)
		}
	}
	switch {
	case e.KnownBot:
		d.Outcome, d.Reason = Block, "known_bot"
	case len(d.GIVT) > 0:
		d.Outcome, d.Reason = Review, d.GIVT[0]
	case len(d.SIVT) > 0:
		d.Outcome, d.Reason = Review, "offline"
	case d.Supply.Exception != (Exception{}):
		d.Outcome, d.Reason = Review, "ownership_review"
	case d.Supply.State == Authorized:
		d.Outcome, d.Reason = Allow, "verified_path"
	default:
		d.Reason = "unverified_path"
	}
}
