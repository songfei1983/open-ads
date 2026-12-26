package internalapi_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/internalapi"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

func TestResolveTracingKeepsGateSemanticsAndInputPrivate(t *testing.T) {
	for _, level := range []slog.Level{slog.LevelInfo, slog.LevelDebug} {
		for _, denied := range []bool{false, true} {
			checkResolveTrace(t, level, denied)
		}
	}
}
func checkResolveTrace(t *testing.T, level slog.Level, denied bool) {
	t.Helper()
	var output bytes.Buffer
	store, gate := newFakeSnapshots(), newFakeGate()
	store.publications["dmp-provider-01|publisher-account-v1"] = snapshot.Publication{
		ProviderID: "dmp-provider-01", Namespace: "publisher-account-v1", SnapshotID: "00000000-0000-4000-8000-000000000002",
	}
	subject := strings.Repeat("33", 32)
	if denied {
		gate.denied["publisher-account-v1:"+subject] = true
	}
	handler := internalapi.NewHandler(internalapi.HandlerOptions{
		Token: testToken, TenantID: testTenantID, Snapshots: store, Gate: gate,
		Logger: slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: level})),
	})
	body := `{"tenant_id":"` + testTenantID + `","namespace":"publisher-account-v1","provider_id":"dmp-provider-01","subject_token":"` + subject + `"}`
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/internal/v1/audiences:resolve", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+testToken)
	request.Header.Set("X-Request-ID", "untrusted-private-header")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || gate.admitted != 1 || (!denied && (gate.finalized != 1 || store.resolveCalls != 1)) || (denied && store.resolveCalls != 0) {
		t.Fatalf("trace changed gate behavior: status=%d denied=%v", response.Code, denied)
	}
	checkTraceOutput(t, level, subject, &output)
}
func checkTraceOutput(t *testing.T, level slog.Level, subject string, output *bytes.Buffer) {
	t.Helper()
	if level == slog.LevelInfo {
		if output.Len() != 0 {
			t.Fatal("default mode unexpectedly logged diagnostics")
		}
		return
	}
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["admit_us"] == nil || record["resolve_id"] == nil {
		t.Fatal("missing phase timing")
	}
	for _, secret := range []string{subject, testToken, testTenantID, "untrusted-private-header"} {
		if strings.Contains(output.String(), secret) {
			t.Fatal("trace exposed an input")
		}
	}
}
