package internalapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/authn"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/internalapi"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/observability"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/retention"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/revocation"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

func exerciseAPI(t *testing.T, h http.Handler, method, path, body string, status int, code string) string {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, "/internal/v1/"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	raw := w.Body.String()
	if w.Code != status || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, raw)
	}
	if code != "" {
		var e struct{ Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil || e.Code != code {
			t.Fatalf("%s: %s", path, raw)
		}
	}
	return strings.TrimSpace(raw)
}

func TestSnapshotDeleteProtectsPublication(t *testing.T) {
	store := newFakeSnapshots()
	h := internalapi.NewHandler(internalapi.HandlerOptions{Token: testToken, Snapshots: store})
	ts := newServerFromHandler(t, h)
	rows := []snapshot.MemberRow{{SubjectToken: strings.Repeat("ab", 32), SubjectKeyVersion: 1, SegmentIDs: []string{"seg-tech"}}}
	create := func() string {
		return createVerifiedSnapshot(t, ts, testToken, "dmp-provider-01", "publisher-account-v1", rows)
	}
	retired := create()
	path := "snapshots/" + retired
	if raw := exerciseAPI(t, h, "POST", path+"/delete", "", 200, ""); !strings.Contains(raw, `"deleted_rows":1`) {
		t.Fatal(raw)
	}
	if raw := exerciseAPI(t, h, "GET", path, "", 200, ""); !strings.Contains(raw, string(snapshot.StatusRetired)) {
		t.Fatal(raw)
	}
	serving := create()
	path = "snapshots/" + serving
	exerciseAPI(t, h, "POST", path+"/publish", "", 200, "")
	exerciseAPI(t, h, "POST", path+"/delete", "", 409, "invalid_state")
	var pubs []snapshot.Publication
	raw := exerciseAPI(t, h, "GET", "publications", "", 200, "")
	if err := json.Unmarshal([]byte(raw), &pubs); err != nil || len(pubs) != 1 || pubs[0].SnapshotID != serving || len(store.rows[serving]) != 1 {
		t.Fatal(raw, err)
	}
}

type sweep struct {
	calls int
	err   error
}

func (s *sweep) Policy() retention.Policy {
	return retention.Policy{MembershipRetention: 48 * time.Hour}
}
func (s *sweep) RunOnce(context.Context) (retention.Report, error) {
	s.calls++
	return retention.Report{DeletedRows: 3}, s.err
}

func TestRetentionRunReportsLeaderConflictAndFailure(t *testing.T) {
	worker := &sweep{}
	h := internalapi.NewHandler(internalapi.HandlerOptions{Token: testToken, Snapshots: newFakeSnapshots(), Retention: worker, Metrics: observability.NewDMPMetrics(observability.NewBusiness())})
	if raw := exerciseAPI(t, h, "GET", "retention:policy", "", 200, ""); !strings.Contains(raw, `"membership_retention_hours":48`) || worker.calls != 0 {
		t.Fatal(raw)
	}
	worker.err = retention.ErrLeaderHeld
	exerciseAPI(t, h, "POST", "retention:run", "", 409, "retention_in_progress")
	worker.err = errors.New("private backend detail")
	if raw := exerciseAPI(t, h, "POST", "retention:run", "", 500, "internal_error"); strings.Contains(raw, "private") {
		t.Fatal(raw)
	}
	worker.err = nil
	if raw := exerciseAPI(t, h, "POST", "retention:run", "", 200, ""); !strings.Contains(raw, `"deleted_rows":3`) || worker.calls != 3 {
		t.Fatal(raw)
	}
}

func TestInvalidRoutesAndBodiesLeaveStoresUntouched(t *testing.T) {
	store, g, rev := newFakeSnapshots(), newFakeGate(), newFakeRevocations()
	opts := internalapi.HandlerOptions{Token: testToken, Snapshots: store}
	h := internalapi.NewHandler(opts)
	for _, path := range []string{"retention:policy", "identity-revocations", "identity-revocations/absent"} {
		exerciseAPI(t, h, "GET", path, "", 503, "internal_api_unconfigured")
	}
	exerciseAPI(t, h, "POST", "retention:run", "", 503, "internal_api_unconfigured")
	opts.Gate, opts.Revocations = g, rev
	h = internalapi.NewHandler(opts)
	for _, path := range []string{"unknown", "snapshots/x/y/z", "snapshots/x/invalid", "identity-revocations/x/y"} {
		exerciseAPI(t, h, "GET", path, "", 404, "not_found")
	}
	for _, path := range []string{"snapshots", "identity-revocations", "snapshots/x/verify"} {
		exerciseAPI(t, h, "DELETE", path, "", 405, "method_not_allowed")
	}
	exerciseAPI(t, h, "GET", "snapshots/missing", "", 404, "not_found")
	for _, action := range []string{"delete", "verify", "publish"} {
		exerciseAPI(t, h, "POST", "snapshots/missing/"+action, "", 404, "not_found")
	}
	for _, body := range []string{"", `{"extra":true}`, `{} {}`} {
		for _, path := range []string{"snapshots", "snapshots/x/rows", "identity:revoke", "audiences:resolve"} {
			exerciseAPI(t, h, "POST", path, body, 400, "invalid_request")
		}
	}
	for _, limit := range []string{"0", "201", "abc"} {
		exerciseAPI(t, h, "GET", "identity-revocations?limit="+limit, "", 400, "invalid_request")
	}
	if len(store.jobs)+len(g.denied)+g.admitted+len(rev.requests)+len(rev.statuses) != 0 {
		t.Fatal("rejected requests changed state")
	}
}

type unavailableSnapshots struct{ *fakeSnapshots }

func (unavailableSnapshots) Resolve(context.Context, snapshot.ResolveInput) (snapshot.ResolveResult, error) {
	return snapshot.ResolveResult{}, snapshot.ErrStoreUnavailable
}
func (unavailableSnapshots) ListJobs(context.Context) ([]snapshot.Job, error) {
	return nil, snapshot.ErrStoreUnavailable
}
func (unavailableSnapshots) ListCurrentPublications(context.Context) ([]snapshot.Publication, error) {
	return nil, snapshot.ErrStoreUnavailable
}

type unavailableHistory struct{ *fakeRevocations }

func (unavailableHistory) ListStatuses(context.Context, int) ([]revocation.Status, error) {
	return nil, revocation.ErrStoreUnavailable
}

func TestUnavailableStoresReleaseAdmission(t *testing.T) {
	g := newFakeGate()
	h := internalapi.NewHandler(internalapi.HandlerOptions{Token: testToken, TenantID: testTenantID, Snapshots: unavailableSnapshots{newFakeSnapshots()}, Gate: g, Revocations: unavailableHistory{newFakeRevocations()}})
	for _, path := range []string{"snapshots", "publications", "identity-revocations"} {
		exerciseAPI(t, h, "GET", path, "", 503, "dependency_unavailable")
	}
	body := `{"tenant_id":"` + testTenantID + `","namespace":"publisher-account-v1","provider_id":"dmp-provider-01","subject_token":"` + strings.Repeat("ab", 32) + `"}`
	raw := exerciseAPI(t, h, "POST", "audiences:resolve", body, 503, "dependency_unavailable")
	if g.admitted != 1 || g.finalized != 1 || strings.Contains(raw, "segments") {
		t.Fatal(raw, g.admitted, g.finalized)
	}
}

func TestForeignCredentialCannotRevokeOrReadHistory(t *testing.T) {
	g, rev := newFakeGate(), newFakeRevocations()
	opts := internalapi.HandlerOptions{Snapshots: newFakeSnapshots(), TenantID: testTenantID, Gate: g, Revocations: rev, Authenticator: authn.NewBearerAuth(authn.Credential{Caller: "operator", Token: testToken, Tenant: "00000000-0000-0000-0000-000000000002", Scopes: []authn.Scope{authn.ScopeIdentityRevoke, authn.ScopeSnapshotsRead}})}
	body := `{"namespace":"publisher-account-v1","subject_tokens":[{"token":"` + strings.Repeat("ab", 32) + `","key_version":1}],"reason_code":"user_request"}`
	foreign := internalapi.NewHandler(opts)
	exerciseAPI(t, foreign, "POST", "identity:revoke", body, 403, "tenant_mismatch")
	if len(g.denied)+len(rev.requests)+len(rev.statuses) != 0 {
		t.Fatal("cross-tenant revocation")
	}
	opts.Authenticator = nil
	opts.Token = testToken
	local := internalapi.NewHandler(opts)
	exerciseAPI(t, local, "POST", "identity:revoke", body, 202, "")
	exerciseAPI(t, foreign, "GET", "identity-revocations", "", 403, "tenant_mismatch")
	raw := exerciseAPI(t, local, "GET", "identity-revocations?limit=200", "", 200, "")
	var history []revocation.Status
	if err := json.Unmarshal([]byte(raw), &history); err != nil || len(history) != 1 || len(rev.requests) != 1 || history[0].RevocationID != rev.requests[0].RevocationID || strings.Contains(raw, strings.Repeat("ab", 32)) {
		t.Fatal(raw, err)
	}
}

type failingBarrier struct {
	*fakeGate
	stage string
}

func (g failingBarrier) Epoch(ctx context.Context) (uint64, error) {
	if g.stage == "epoch" {
		return 0, context.DeadlineExceeded
	}
	return g.fakeGate.Epoch(ctx)
}

func (g failingBarrier) Deny(ctx context.Context, ns, token, reason string) (uint64, error) {
	if g.stage == "deny" {
		return 0, context.DeadlineExceeded
	}
	return g.fakeGate.Deny(ctx, ns, token, reason)
}

func (g failingBarrier) InFlight(context.Context, string, string) (uint64, error) {
	return 0, context.DeadlineExceeded
}

func TestRevokeDistinguishesFailedBarrierFromPendingDrain(t *testing.T) {
	body := `{"namespace":"publisher-account-v1","subject_tokens":[{"token":"` + strings.Repeat("cd", 32) + `","key_version":1}],"reason_code":"user_request"}`
	for _, stage := range []string{"epoch", "deny", "drain"} {
		t.Run(stage, func(t *testing.T) {
			g, rev := failingBarrier{newFakeGate(), stage}, newFakeRevocations()
			h := internalapi.NewHandler(internalapi.HandlerOptions{Token: testToken, TenantID: testTenantID, Snapshots: newFakeSnapshots(), Gate: g, Revocations: rev, Metrics: observability.NewDMPMetrics(observability.NewBusiness())})
			if stage != "drain" {
				exerciseAPI(t, h, "POST", "identity:revoke", body, 503, "policy_state_unavailable")
				if len(g.denied)+len(rev.requests)+len(rev.statuses) != 0 {
					t.Fatal("failed barrier persisted a revocation")
				}
				return
			}
			raw := exerciseAPI(t, h, "POST", "identity:revoke", body, 202, "")
			var result revocation.Status
			if err := json.Unmarshal([]byte(raw), &result); err != nil || result.OnlineStatus != revocation.OnlinePending || len(g.denied) != 1 || len(rev.requests) != 1 || rev.statuses[result.RevocationID].OnlineStatus != revocation.OnlinePending {
				t.Fatal(raw, err)
			}
		})
	}
}
