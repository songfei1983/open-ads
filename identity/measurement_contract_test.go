package identity_test

import (
	"encoding/json"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Unsigned data dictionary examples only. This test must never grant access.
func measurementExample(t *testing.T) map[string]map[string]any {
	t.Helper()
	raw, err := os.ReadFile("testdata/measurement-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample map[string]map[string]any
	if err := json.Unmarshal(raw, &sample); err != nil {
		t.Fatal(err)
	}
	return sample
}
func TestMeasurementV1Dictionary(t *testing.T) {
	sample := measurementExample(t)
	fields := map[string]string{
		"decision": "schema_version issuer tenant purpose region provider subject_ref policy_version consent_revision deny_epoch recipient key_id request_binding decision normalized_digest issued_at expires_at",
		"context":  "media_type width height language",
		"event":    "schema_version tenant event_id source event_type auction_id imp_id bid_id occurred_at received_at config_version policy_version model_version experiment_version consent_decision_ref synthetic",
	}
	if len(sample) != len(fields) {
		t.Fatal("unexpected fixture section")
	}
	for section, keys := range fields {
		row := sample[section]
		if !exactKeys(row, keys) {
			t.Fatalf("%s dictionary drift", section)
		}
		for _, field := range []string{"user", "device", "regs", "ip", "assertion", "email", "phone", "click_ref"} {
			leaked := maps.Clone(row)
			leaked[field] = "forbidden"
			if exactKeys(leaked, keys) {
				t.Fatalf("%s accepted %s", section, field)
			}
		}
	}
	d, e := sample["decision"], sample["event"]
	if d["issuer"] != "dmp" || d["schema_version"] != float64(1) || e["schema_version"] != float64(1) || e["synthetic"] != true || d["tenant"] != e["tenant"] || d["policy_version"] != e["policy_version"] {
		t.Fatal("version, authority or tenant mismatch")
	}
	if e["event_type"] != "impression" || e["source"] != "ssp" || d["request_binding"] != e["auction_id"].(string)+"/"+e["imp_id"].(string) {
		t.Fatal("wrong source or request binding")
	}
}

func exactKeys(row map[string]any, keys string) bool {
	names := strings.Fields(keys)
	if len(row) != len(names) {
		return false
	}
	for _, name := range names {
		if _, ok := row[name]; !ok {
			return false
		}
	}
	return true
}

func TestMeasurementV1Window(t *testing.T) {
	d := measurementExample(t)["decision"]
	start, err := time.Parse(time.RFC3339, d["issued_at"].(string))
	if err != nil {
		t.Fatal(err)
	}
	expiry, err := time.Parse(time.RFC3339, d["expires_at"].(string))
	if err != nil || expiry.Sub(start) != time.Minute {
		t.Fatal("expected 60-second boundary example")
	}
	for _, v := range []struct {
		ttl, upstream, now time.Duration
		want               bool
	}{
		{60, 60, 0, true}, {60, 60, 59, true}, {60, 60, 60, false}, {60, 59, 1, false},
		{61, 61, 1, false}, {0, 60, 0, false}, {60, 60, -1, false},
	} {
		end := start.Add(v.ttl * time.Second)
		now := start.Add(v.now * time.Second)
		claims := exampleDecision(t)
		claims.ExpiresAt = end
		valid := claims.MatchesIdentityClaims(claims.ConsentScope, now, start.Add(v.upstream*time.Second))
		if valid != v.want {
			t.Fatalf("window %+v", v)
		}
	}
}

func exampleDecision(t *testing.T) identity.ConsentDecision {
	t.Helper()
	b, err := json.Marshal(measurementExample(t)["decision"])
	if err != nil {
		t.Fatal(err)
	}
	var d identity.ConsentDecision
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestConsentScope(t *testing.T) {
	d := exampleDecision(t)
	for _, change := range []func(*identity.ConsentDecision){
		func(c *identity.ConsentDecision) { c.Tenant = "fixture-b" },
		func(c *identity.ConsentDecision) { c.Recipient = "ssp-b" },
		func(c *identity.ConsentDecision) { c.Purpose = "frequency" },
		func(c *identity.ConsentDecision) { c.DenyEpoch++ },
		func(c *identity.ConsentDecision) { c.ConsentRevision++ },
		func(c *identity.ConsentDecision) { c.Decision = "deny" },
		func(c *identity.ConsentDecision) { c.Issuer = "ssp" },
	} {
		c := d
		change(&c)
		if c.MatchesIdentityClaims(d.ConsentScope, d.IssuedAt, d.ExpiresAt) {
			t.Fatal("mismatched claims accepted")
		}
	}
	for _, purpose := range []string{"", "training", "contextual", "unknown"} {
		c := d
		c.Purpose = purpose
		if c.MatchesIdentityClaims(c.ConsentScope, d.IssuedAt, d.ExpiresAt) {
			t.Fatal("unsupported purpose")
		}
	}
	d.SubjectRef = ""
	if d.MatchesIdentityClaims(d.ConsentScope, d.IssuedAt, d.ExpiresAt) {
		t.Fatal("missing subject")
	}
}
