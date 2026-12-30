//go:build consentlive && reportlive

package consent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/songfei1983/open-ads/identity"
)

// matchesPairedTarget compares evidence only. The grant must come from the
// pre-deny authority snapshot and the ticket from its delivered handoff.
// The worker still needs a live drained claim and exactly one matching row.
func matchesPairedTarget(k TaskKey, s identity.ConsentScope, delivered []byte, rowHash string) bool {
	if _, err := NewCheckpoint(k); err != nil || k.Action != EraseMetrics || k.Tenant != s.Tenant || k.SubjectRef != s.SubjectRef || s.DenyEpoch == 0 || k.DenyEpoch-1 != s.DenyEpoch {
		return false
	}
	if s.Provider != "synthetic" || s.Region != "test" || s.Purpose != "measurement" || !scopeDigest.MatchString(s.NormalizedDigest) || k.Scope != metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding) {
		return false
	}
	adv, _, _ := strings.Cut(strings.TrimPrefix(s.RequestBinding, "metrics/v1/USD/7d/order/"), "/")
	subject := sha256.Sum256([]byte("fixture-report/v1/" + s.Tenant + "/" + adv))
	if fmt.Sprintf("%x", subject) != s.SubjectRef || len(delivered) != sha256.Size || !bytes.Equal(ticket(s), delivered) {
		return false
	}
	return rowHash == pairedHash(delivered)
}
func pairedHash(delivered []byte) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%x", delivered)))
	return fmt.Sprintf("%x", digest)
}

// pairedTarget resolves evidence only. Even after a lost reply, require the
// current handoff to be delivered and every in-flight claim to have drained.
func (a *Synthetic) pairedTarget(ctx context.Context, k TaskKey) (string, error) {
	if _, err := NewCheckpoint(k); err != nil || k.Tenant != a.authority.tenant || k.Action != EraseMetrics {
		return "", ErrDenied
	}
	var id []byte
	var hash string
	err := a.db.QueryRowContext(ctx, `SELECT w.paired_ticket,w.paired_hash FROM synthetic_withdrawal_task w
 JOIN synthetic_handoff h ON h.tenant=w.tenant AND h.subject_ref=w.subject_ref AND h.ticket=w.paired_ticket`+drainedTask+`
 AND w.state='pending' AND w.paired_state IN ('sending','delivered') AND h.state='delivered'`,
		k.Tenant, k.SubjectRef, k.Scope, k.DenyEpoch, k.Action).Scan(&id, &hash)
	if err != nil || hash != pairedHash(id) {
		return "", ErrPending
	}
	return hash, nil
}
