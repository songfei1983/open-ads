//go:build consentlive

package consent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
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

func TestStoredOrderBinding(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	adv := strings.Repeat("a", 32)
	s.Tenant, s.Provider, s.Purpose, s.KeyID = "order-test", "synthetic", "attribution", "report-v1"
	s.Recipient, s.RequestBinding = "dsp-report", "order/"+adv
	s.SubjectRef = fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-report/v1/"+s.Tenant+"/"+adv)))
	scope := orderScope(s)
	if scope == "" {
		t.Fatal("missing source scope")
	}
	bad := s
	bad.SubjectRef = strings.Repeat("f", 64)
	if orderScope(bad) != "" {
		t.Fatal("wrong subject")
	}
	bad = s
	bad.RequestBinding = "order/other"
	if orderScope(bad) != "" {
		t.Fatal("arbitrary target")
	}
	a := replica(t, s, key)
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.provision(ctx, s, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := a.BeginDeny(ctx, s.SubjectRef); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_withdrawal_task WHERE tenant=? AND subject_ref=? AND scope_digest=? AND deny_epoch=8 AND action='unlink_order' AND state='pending' AND claim_id IS NULL", s.Tenant, s.SubjectRef, scope).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("unexpected source task", err)
	}
}

// The consent-only build must also distinguish an absent handoff from
// evidence belonging to another grant. This transaction never writes.
func TestWithdrawalHandoffLock(t *testing.T) {
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant, s.Provider, s.Purpose, s.Recipient = "lock-test", "synthetic", "measurement", "local-analytics"
	s.RequestBinding = "metrics/v1/USD/7d/order/" + strings.Repeat("c", 32) + "/" + strings.Repeat("d", 32)
	s.SubjectRef = fmt.Sprintf("%x", sha256.Sum256([]byte("fixture-report/v1/lock-test/"+strings.Repeat("c", 32))))
	a := replica(t, s, key)
	tx, err := a.db.BeginTx(ctx, nil)
	must(t, err)
	defer func() { must(t, tx.Rollback()) }()
	data, err := json.Marshal(s)
	must(t, err)
	id := ticket(s)
	phase, err := lockPairedHandoff(ctx, tx, s.Tenant, s.SubjectRef, data, id)
	if err != nil || phase != "absent" {
		t.Fatal("missing handoff incorrectly resolved", err)
	}
	id[0] ^= 1
	if _, err = lockPairedHandoff(ctx, tx, s.Tenant, s.SubjectRef, data, id); err == nil {
		t.Fatal("mismatched ticket accepted")
	}
}
