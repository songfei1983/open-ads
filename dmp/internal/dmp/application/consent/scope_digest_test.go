//go:build consentlive && reportlive

package consent

import (
	"strings"
	"testing"
)

func TestCheckpointScopeDigest(t *testing.T) {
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
