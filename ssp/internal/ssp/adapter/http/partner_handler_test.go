package http_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPartnerHandlerRouteIsMounted(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	recorder := httptest.NewRecorder()
	h.server.Handler().ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/partner/v1/", nil))
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "partner_unavailable") {
		t.Fatalf("unconfigured partner route: %d %s", recorder.Code, recorder.Body.String())
	}

	h.server.SetPartnerHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	recorder = httptest.NewRecorder()
	h.server.Handler().ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/partner/v1/dsp-endpoints/abc/creative-registry", nil))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("configured partner route: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestPartnerNonceScopeUsesSharedStore(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.cfg.RequestSignatureTTL = 5 * time.Minute
	stub := &sharedNonceStub{reply: "OK"}
	h.server.SetSharedValkey(stub)
	if !h.server.ConsumePartnerNonce(context.Background(), strings.Repeat("d", 32), "partner-nonce-shared", time.Now().UTC()) {
		t.Fatal("expected the shared nonce store response to accept the partner nonce")
	}
	found := false
	for _, call := range stub.calls {
		if len(call) == 6 && call[0] == "SET" && strings.Contains(call[1], ":partner:") {
			found = true
		}
	}
	if !found {
		t.Fatalf("partner nonce did not use a partner-scoped shared key: %#v", stub.calls)
	}
}
