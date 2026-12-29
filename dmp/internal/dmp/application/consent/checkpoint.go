//go:build consentlive && reportlive

package consent

import "regexp"

type Action string
type Outcome string

const (
	UnlinkOrder  Action  = "unlink_order"
	EraseMetrics Action  = "erase_metrics"
	RevokeExport Action  = "revoke_export"
	Unknown      Outcome = "unknown"
	Verified     Outcome = "verified"
)

// TaskKey is the full storage and idempotency key. Scope is an opaque digest
// of the trusted destination and resource binding, never a caller-supplied path.
type TaskKey struct {
	Tenant     string `json:"tenant"`
	SubjectRef string `json:"subject_ref"`
	Scope      string `json:"scope"`
	DenyEpoch  uint64 `json:"deny_epoch"`
	Action     Action `json:"action"`
}

type Checkpoint struct {
	Key   TaskKey `json:"key"`
	State string  `json:"state"`
}

var scopeDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func NewCheckpoint(k TaskKey) (Checkpoint, error) {
	if !tenantName.MatchString(k.Tenant) || !validSubject(k.SubjectRef) || !scopeDigest.MatchString(k.Scope) || k.DenyEpoch == 0 {
		return Checkpoint{}, ErrDenied
	}
	if k.Action != EraseMetrics && k.Action != UnlinkOrder && k.Action != RevokeExport {
		return Checkpoint{}, ErrDenied
	}
	return Checkpoint{Key: k, State: "pending"}, nil
}

// Apply is a pure transition. The adapter must lock the current tombstone,
// check its epoch and authenticate the destination's result before Verified.
// Timeouts, lost acknowledgements and unresolved handoffs remain Unknown.
func (c Checkpoint) Apply(key TaskKey, result Outcome) (Checkpoint, error) {
	if _, err := NewCheckpoint(c.Key); err != nil || key != c.Key {
		return c, ErrDenied
	}
	if c.State != "pending" && c.State != "confirmed" {
		return c, ErrDenied
	}
	switch result {
	case Verified:
		c.State = "confirmed"
	case Unknown:
	default:
		return c, ErrDenied
	}
	return c, nil
}
