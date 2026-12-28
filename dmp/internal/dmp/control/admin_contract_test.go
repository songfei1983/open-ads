package control_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
)

func TestAdminWriteBoundaries(t *testing.T) {
	ts, store := newTestServer(t, newMemoryStore())
	for _, collection := range []string{"namespaces", "providers", "segments"} {
		path := "/admin/v1/" + collection
		for _, tc := range []struct {
			method, suffix, body string
			want                 int
		}{
			{"POST", "", "", 400}, {"POST", "", "{} {}", 400}, {"POST", "", "{}", 422},
			{"PUT", "/item", "{", 400}, {"PUT", "/item", "{}", 422}, {"PUT", "/item", `{"version":1}`, 422},
			{"DELETE", "", "", 405},
		} {
			if status, p := call(t, ts, tc.method, path+tc.suffix, tc.body); status != tc.want {
				t.Fatalf("%s %+v: %d %v", collection, tc, status, p)
			}
		}
		if status, b := rawCall(t, ts, "GET", path); status != 200 || strings.TrimSpace(string(b)) != "[]" {
			t.Fatalf("%s: %d %s", path, status, b)
		}
	}
	entries, err := store.ListAudit(t.Context(), control.AuditQuery{})
	if err != nil || len(entries) != 9 {
		t.Fatalf("validation refusals: %+v %v", entries, err)
	}
	for _, e := range entries {
		if e.Outcome != control.OutcomeRejected {
			t.Fatalf("unexpected audit: %+v", e)
		}
	}
}

type failedAdmin struct{ control.Store }

func (failedAdmin) ListProviders(context.Context) ([]control.Provider, error) {
	return nil, control.ErrStoreUnavailable
}
func (failedAdmin) ListSegments(context.Context) ([]control.Segment, error) {
	return nil, errors.New("private backend detail")
}
func (failedAdmin) ListAudit(context.Context, control.AuditQuery) ([]control.AuditEntry, error) {
	return nil, control.ErrStoreUnavailable
}
func (failedAdmin) UnfinishedIntents(context.Context, time.Duration, int) ([]control.AuditEntry, error) {
	return nil, control.ErrStoreUnavailable
}
func (failedAdmin) FindDuplicateVersions(context.Context) ([]control.DuplicateVersion, error) {
	return nil, control.ErrStoreUnavailable
}
func (failedAdmin) PruneDuplicateVersions(context.Context, bool) (control.PruneReport, error) {
	return control.PruneReport{}, control.ErrStoreUnavailable
}

func TestAdminReadBoundaries(t *testing.T) {
	ts, _ := newTestServer(t, newMemoryStore())
	failed, _ := newTestServer(t, failedAdmin{newMemoryStore()})
	for _, path := range []string{"audit", "audit/unfinished"} {
		url := "/admin/v1/" + path
		for _, limit := range []string{"0", "201", "abc"} {
			if status, p := call(t, ts, "GET", url+"?limit="+limit, ""); status != 400 {
				t.Fatalf("%s %s: %d %v", path, limit, status, p)
			}
		}
		if status, b := rawCall(t, ts, "GET", url+"?limit=200"); status != 200 || strings.TrimSpace(string(b)) != "[]" {
			t.Fatalf("%s: %d %s", url, status, b)
		}
		if status, _ := call(t, ts, "POST", url, ""); status != 405 {
			t.Fatalf("%s: %d", url, status)
		}
	}
	for _, path := range []string{"audit", "audit/unfinished", "providers", "segments", "maintenance/duplicate-versions"} {
		want := 503
		if path == "segments" {
			want = 500
		}
		if status, b := rawCall(t, failed, "GET", "/admin/v1/"+path); status != want || strings.Contains(string(b), "private backend detail") {
			t.Fatalf("%s: %d %s", path, status, b)
		}
	}
}
func TestAdminMaintenanceBoundaries(t *testing.T) {
	ts, _ := newTestServer(t, newMemoryStore())
	failed, _ := newTestServer(t, failedAdmin{newMemoryStore()})
	const path = "/admin/v1/maintenance/duplicate-versions"
	for _, method := range []string{"GET", "POST"} {
		if status, _ := call(t, ts, method, path, ""); status != 503 {
			t.Fatalf("unsupported %s: %d", method, status)
		}
	}
	if status, _ := call(t, failed, "POST", path, "{"); status != 400 {
		t.Fatalf("invalid sweep: %d", status)
	}
	if status, _ := call(t, failed, "POST", path, ""); status != 503 {
		t.Fatalf("failed sweep: %d", status)
	}
	if status, _ := call(t, failed, "DELETE", path, ""); status != 405 {
		t.Fatalf("delete sweep: %d", status)
	}
}
