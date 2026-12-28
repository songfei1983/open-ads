package http_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	adapterHTTP "github.com/songfei1983/open-ads/dmp/internal/dmp/adapter/http"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/authn"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/config"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/observability"
	"github.com/songfei1983/open-ads/identity/securehttp"
)

type namespaceRecorder struct {
	control.Store
	writes []control.Mutation
}

func (s *namespaceRecorder) CreateNamespace(_ context.Context, input control.NamespaceInput, meta control.Mutation) (control.Namespace, error) {
	s.writes = append(s.writes, meta)
	return control.Namespace{ID: input.ID}, nil
}

func (*namespaceRecorder) ListNamespaces(context.Context) ([]control.Namespace, error) {
	panic("private store detail")
}

func TestControlWorkloadAndOperatorAuthorization(t *testing.T) {
	const body = `{"id":"publisher-account-v1","display_name":"Publisher account","hashing_algorithm":"hmac-sha256","subject_key_version":1,"retention_months":3}`
	cfg := &config.Config{TLS: &securehttp.Config{}, AdminTenantID: "tenant", AdminActor: "operator", AdminToken: "operator-token", MTLSIdentities: map[string]authn.Identity{
		"spiffe://test/reader":  {Caller: "reader", Tenant: "tenant", Scopes: []authn.Scope{authn.ScopeSnapshotsRead}},
		"spiffe://test/foreign": {Caller: "writer", Tenant: "other", Scopes: []authn.Scope{authn.ScopeSnapshotsWrite}},
		"spiffe://test/writer":  {Caller: "writer", Tenant: "tenant", Scopes: []authn.Scope{authn.ScopeSnapshotsWrite}},
	}}
	store := &namespaceRecorder{}
	srv := adapterHTTP.NewServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), adapterHTTP.WithControlStore(store), adapterHTTP.WithBusinessMetrics(observability.NewDMPMetrics(observability.NewBusiness())))
	for _, tc := range []struct {
		method, peer, token string
		status              int
	}{
		{"POST", "", cfg.AdminToken, 401},
		{"POST", "unknown", cfg.AdminToken, 401},
		{"POST", "reader", cfg.AdminToken, 403},
		{"POST", "foreign", cfg.AdminToken, 403},
		{"POST", "writer", "wrong", 401},
		{"GET", "writer", cfg.AdminToken, 500},
		{"POST", "writer", cfg.AdminToken, 201},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "/admin/v1/namespaces", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set("Content-Type", "application/json")
		if tc.peer != "" {
			uri := &url.URL{Scheme: "spiffe", Host: "test", Path: "/" + tc.peer}
			r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{URIs: []*url.URL{uri}}}}}
		}
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, r)
		if w.Code != tc.status || strings.Contains(w.Body.String(), "private store detail") {
			t.Fatalf("%s %s: %d %s", tc.method, tc.peer, w.Code, w.Body.String())
		}
		if tc.status != 201 {
			if len(store.writes) != 0 {
				t.Fatal("unexpected namespace write", store.writes)
			}
			continue
		}
		id := w.Header().Get("X-Request-ID")
		if id == "" || len(store.writes) != 1 || store.writes[0] != (control.Mutation{Actor: cfg.AdminActor, RequestID: id}) {
			t.Fatal(id, store.writes)
		}
	}
}

func TestShutdownBeforeStartKeepsReadinessClosed(t *testing.T) {
	srv := newTestServer()
	if err := srv.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	if err := srv.RefreshReadiness(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal(w.Code)
	}
}
