//go:build consentlive && reportlive

package consent

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

func TestPairedTarget(t *testing.T) {
	adv := strings.Repeat("a", 32)
	s := identity.ConsentScope{Tenant: "a", SubjectRef: fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-report/v1/a/"+adv))), Provider: "synthetic", Region: "test", Purpose: "measurement", Recipient: "local-analytics", RequestBinding: "metrics/v1/USD/7d/order/" + adv + "/" + strings.Repeat("b", 32), NormalizedDigest: strings.Repeat("d", 64), DenyEpoch: 1}
	k := TaskKey{s.Tenant, s.SubjectRef, metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding), 2, EraseMetrics}
	id := ticket(s)
	row := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%x", id))))
	if !matchesPairedTarget(k, s, id, row) {
		t.Fatal("lost bound row")
	}
	for _, change := range []func(*TaskKey){
		func(x *TaskKey) { x.Tenant = "b" }, func(x *TaskKey) { x.SubjectRef = strings.Repeat("e", 64) }, func(x *TaskKey) { x.Scope = strings.Repeat("f", 64) }, func(x *TaskKey) { x.DenyEpoch++ }, func(x *TaskKey) { x.Action = UnlinkOrder },
	} {
		bad := k
		change(&bad)
		if matchesPairedTarget(bad, s, id, row) {
			t.Fatal("wrong task")
		}
	}
	other := s
	other.NormalizedDigest = strings.Repeat("c", 64)
	if matchesPairedTarget(k, other, id, row) || matchesPairedTarget(k, s, ticket(other), row) || matchesPairedTarget(k, s, id, strings.Repeat("0", 64)) {
		t.Fatal("wrong content, ticket or row")
	}
}
