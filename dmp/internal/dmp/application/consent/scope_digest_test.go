//go:build consentlive

package consent

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func TestCheckpointScopeDigest(t *testing.T) {
	scopeDigest := regexp.MustCompile("^[0-9a-f]{64}$")
	binding := "metrics/v1/USD/7d/order/" + strings.Repeat("a", 32) + "/" + strings.Repeat("b", 32)
	const dest = "local-analytics"
	first := metricScope("a", dest, metricSink, binding)
	if !scopeDigest.MatchString(first) || first != metricScope("a", dest, metricSink, binding) {
		t.Fatal("unstable digest")
	}
	seen := map[string]bool{first: true}
	for _, d := range []string{metricScope("b", dest, metricSink, binding), metricScope("a", dest, "second-fixture", binding), metricScope("a", dest, metricSink, binding[:len(binding)-1]+"c")} {
		if !scopeDigest.MatchString(d) || seen[d] {
			t.Fatal("scope collision")
		}
		seen[d] = true
	}
	if metricScope("a", "other", metricSink, binding) != "" || metricScope("a", dest, metricSink, "../../ledger") != "" || metricScope("a", dest, "/ledger", binding) != "" || metricScope("", dest, metricSink, binding) != "" {
		t.Fatal("untrusted destination")
	}
}

func TestStoredWithdrawalBinding(t *testing.T) {
	s, _, _ := fixture(t)
	s.Purpose, s.Recipient = "measurement", "local-analytics"
	s.RequestBinding = "metrics/v1/USD/7d/order/" + strings.Repeat("c", 32) + "/" + strings.Repeat("d", 32)
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	digest := []byte(metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding))
	if !validTarget(s.Tenant, s.SubjectRef, s.DenyEpoch, data, digest) {
		t.Fatal("valid target rejected")
	}
	if validTarget("other", s.SubjectRef, s.DenyEpoch, data, digest) ||
		validTarget(s.Tenant, "other", s.DenyEpoch, data, digest) ||
		validTarget(s.Tenant, s.SubjectRef, s.DenyEpoch+1, data, digest) ||
		validTarget(s.Tenant, s.SubjectRef, s.DenyEpoch, nil, digest) ||
		validTarget(s.Tenant, s.SubjectRef, s.DenyEpoch, data, nil) {
		t.Fatal("unbound target accepted")
	}
}
