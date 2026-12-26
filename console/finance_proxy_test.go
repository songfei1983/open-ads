package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConsoleFinanceCredentialIsLimitedToReadOnlyPaths(t *testing.T) {
	for _, service := range []struct {
		name, read, audit, write, config string
	}{
		{"ssp", "/publisher-payable", "/billable-outbox", "/publisher-payable/entry:reversal", "/placements"},
		{"dsp", "/spend-ledger", "/spend-ledger/audit", "/spend-ledger/entry/reversal", "/campaigns"},
	} {
		t.Run(service.name, func(t *testing.T) {
			for _, tc := range []financeCase{
				{"ledger read", "GET", service.read, "admin-fixture", "finance-fixture", 200},
				{"secondary read", "GET", service.audit, "admin-fixture", "finance-fixture", 200},
				{"config uses admin", "GET", service.config, "admin-fixture", "admin-fixture", 200},
				{"write never borrows finance", "POST", service.write, "admin-fixture", "admin-fixture", 200},
				{"finance only read", "GET", service.read, "", "finance-fixture", 200},
				{"finance only cannot write", "POST", service.write, "", "", 503},
				{"finance only cannot read config", "GET", service.config, "", "", 503},
				{"suffix cannot borrow finance", "GET", service.read + "/unexpected", "", "", 503},
				{"method is still bounded", "DELETE", service.read, "admin-fixture", "", 405},
			} {
				t.Run(tc.name, func(t *testing.T) {
					checkFinanceCase(t, service.name, tc)
				})
			}
		})
	}
}

type financeCase struct {
	name, method, path, admin, want string
	status                          int
}

func checkFinanceCase(t *testing.T, service string, tc financeCase) {
	t.Helper()
	calls := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			t.Error("browser cookie reached the backend")
		}
		calls <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(`{"ok":true}`)); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()
	prefix := strings.ToUpper(service)
	t.Setenv(prefix+"_ADMIN_URL", upstream.URL)
	t.Setenv(prefix+"_ADMIN_TOKEN", tc.admin)
	t.Setenv(prefix+"_FINANCE_TOKEN", "finance-fixture")
	handler := newSSPAdminProxy()
	if service == "dsp" {
		handler = newDSPAdminProxy()
	}
	r := httptest.NewRequestWithContext(t.Context(), tc.method, "/api/"+service+"/admin/v1"+tc.path, nil)
	r.Header.Set("Cookie", "browser=private")
	r.Header.Set("Authorization", "Bearer attacker")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != tc.status {
		t.Fatalf("status %d, want %d", w.Code, tc.status)
	}
	if tc.want != "" {
		if got := <-calls; got != "Bearer "+tc.want {
			t.Errorf("wrong server-side credential selected")
		}
	} else if len(calls) != 0 {
		t.Error("blocked request reached backend")
	}
	if strings.Contains(w.Body.String(), "finance-fixture") || strings.Contains(w.Body.String(), "admin-fixture") {
		t.Error("response exposed a credential")
	}
}
