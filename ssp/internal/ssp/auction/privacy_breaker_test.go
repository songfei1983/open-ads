package auction

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildWireRequestForwardsPrivacyAndMergesDMPData(t *testing.T) {
	wire := buildWireRequest(Request{
		Currency: "USD", Width: 728, Height: 90,
		User:   json.RawMessage(`{"id":"publisher-user-1","ext":{"consent":"tc-string"}}`),
		Device: json.RawMessage(`{"ua":"test-agent","lmt":1}`),
		Regs:   json.RawMessage(`{"coppa":1,"ext":{"us_privacy":"1YNN"}}`),
	})
	encoded, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, want := range []string{`"id":"publisher-user-1"`, `"consent":"tc-string"`, `"device":{"ua":"test-agent","lmt":1}`, `"regs":{"coppa":1,"ext":{"us_privacy":"1YNN"}}`} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing privacy field %s in %s", want, text)
		}
	}
}

func TestDSPCircuitBreakerOpensAfterFailureAndAllowsProbeAfterCooldown(t *testing.T) {
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	breaker := newDSPCircuitBreaker(2, time.Second)
	breaker.record("endpoint-1", "error", now)
	if !breaker.allow("endpoint-1", now) {
		t.Fatal("breaker must stay closed below threshold")
	}
	breaker.record("endpoint-1", "timeout", now)
	if breaker.allow("endpoint-1", now) {
		t.Fatal("breaker must open at threshold")
	}
	if !breaker.allow("endpoint-1", now.Add(time.Second)) {
		t.Fatal("breaker must allow a probe after cooldown")
	}
	breaker.record("endpoint-1", "error", now.Add(time.Second))
	if breaker.allow("endpoint-1", now.Add(time.Second)) {
		t.Fatal("failed probe must reopen the breaker")
	}
	breaker.record("endpoint-1", "ok", now.Add(2*time.Second))
	if !breaker.allow("endpoint-1", now.Add(2*time.Second)) {
		t.Fatal("success must close the breaker")
	}
}
