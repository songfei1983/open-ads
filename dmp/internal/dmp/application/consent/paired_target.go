//go:build consentlive && reportlive

package consent

import (
	"bytes"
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
	digest := sha256.Sum256([]byte(fmt.Sprintf("%x", delivered)))
	return rowHash == fmt.Sprintf("%x", digest)
}
