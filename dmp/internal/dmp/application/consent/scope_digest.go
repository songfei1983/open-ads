//go:build consentlive

package consent

import (
	"crypto/sha256"
	"fmt"
	"github.com/songfei1983/open-ads/identity"
	"regexp"
)

// Logical resource in the isolated receiver, never a host, SQL name or URL.
const metricSink = "synthetic-metrics-v1"

var metricBinding = regexp.MustCompile("^metrics/v1/USD/7d/order/[0-9a-f]{32}/[0-9a-f]{32}$")

// Only the trusted adapter selects sink. NUL is excluded from every field.
func metricScope(tenant, recipient, sink, binding string) string {
	if !tenantName.MatchString(tenant) || recipient != "local-analytics" || !tenantName.MatchString(sink) || !metricBinding.MatchString(binding) {
		return ""
	}
	input := fmt.Sprintf("open-ads/withdrawal/erase_metrics/v1\x00%s\x00%s\x00%s\x00%s", tenant, recipient, sink, binding)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(input)))
}

var orderBinding = regexp.MustCompile("^order/[0-9a-f]{32}$")
var orderDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func orderScope(s identity.ConsentScope) string {
	if s.Purpose != "attribution" || s.Recipient != "dsp-report" || s.Provider != "synthetic" || s.Region != "test" || !orderBinding.MatchString(s.RequestBinding) || !orderDigest.MatchString(s.NormalizedDigest) {
		return ""
	}
	expected := sha256.Sum256([]byte("fixture-report/v1/" + s.Tenant + "/" + s.RequestBinding[6:]))
	if fmt.Sprintf("%x", expected) != s.SubjectRef {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("unlink_order/v1\x00"+s.Tenant+"\x00"+s.RequestBinding+"\x00"+s.NormalizedDigest)))
}
