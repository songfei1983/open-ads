package control

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

func draftHandler(t *testing.T, steps ...dbCall) http.Handler {
	t.Helper()
	iam := contractStore(t, tenantCall("SELECT t.epoch", int64(7), int64(7)), tenantCall("SELECT 1 FROM tenant", int64(1)))
	demand := contractStore(t, steps...)
	supply := contractStore(t)
	p := rbac.Principal{Tenant: rbac.ID(raw(ctlTenant)), Organization: rbac.ID(raw(ctlItem)), Actor: rbac.ID{2}, Membership: rbac.ID{3}, Kind: "advertiser", Epoch: 7}
	s := rbac.Session{Subject: p, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "advertiser_operator", Scope: "advertiser", Target: p.Organization}}}
	cfg := []DraftTenant{{Tenant: p.Tenant, Advertisers: []rbac.ID{p.Organization}}}
	h, err := NewSyntheticCampaignHandler(iam.db, supply.db, demand.db, cfg, map[string]rbac.Session{ctlCreative: s})
	if err != nil {
		t.Fatal(err)
	}
	cfg[0].Advertisers[0] = rbac.ID{}
	return h
}

func draftRequest(ctx context.Context, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+ctlCreative)
	req.Header.Set("Idempotency-Key", ctlCampaign)
	req.Header.Set("X-Tenant-ID", "forged")
	req.Header.Set("X-Actor", "forged")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

const draftPath = "/admin/v2/advertisers/" + ctlItem + "/campaigns"
const draftBody = `{"starts_at":"2026-12-28T00:00:00Z"}`

func TestRuntimeDraft(t *testing.T) {
	steps := []dbCall{call("BEGIN"), tenantCall("FROM tenant_fence", int64(7)), resourceCall("FROM advertiser", ctlItem, int64(1))}
	for _, tc := range []struct {
		method, path string
		tail         []dbCall
		status       int
	}{
		{"POST", draftPath, []dbCall{resourceCall("FROM synthetic_campaign_receipt", ctlItem), tenantCall("INSERT INTO campaign"), resourceCall("INSERT INTO synthetic_campaign_receipt", ctlItem), call("COMMIT")}, 201},
		{"POST", draftPath, []dbCall{resourceCall("FROM synthetic_campaign_receipt", ctlItem), tenantCall("INSERT INTO campaign"), resourceCall("INSERT INTO synthetic_campaign_receipt", ctlItem).fail(errStorage), call("ROLLBACK")}, 503},
		{"GET", draftPath + "/" + ctlCampaign, []dbCall{resourceCall("FROM synthetic_campaign_receipt", ctlItem, raw(ctlCampaign), contractDay, nil), call("COMMIT")}, 200},
		{"GET", draftPath + "/" + ctlCampaign, []dbCall{resourceCall("FROM synthetic_campaign_receipt", ctlItem), call("ROLLBACK")}, 404},
	} {
		h := draftHandler(t, append(steps, tc.tail...)...)
		w := draftRequest(t.Context(), h, tc.method, tc.path, draftBody)
		if w.Code != tc.status {
			t.Fatal(tc.method, w.Code, w.Body.String())
		}
	}
}

func TestRuntimeClosed(t *testing.T) {
	db := func() *sql.DB { return contractStore(t).db }
	if _, err := NewSyntheticCampaignHandler(db(), db(), db(), make([]DraftTenant, 33), nil); err == nil {
		t.Fatal("unbounded")
	}
	cfg := DraftTenant{Tenant: rbac.ID{1}, Advertisers: []rbac.ID{{2}}}
	if _, err := NewSyntheticCampaignHandler(db(), db(), db(), []DraftTenant{cfg, cfg}, nil); err == nil {
		t.Fatal("duplicate")
	}
	h, err := NewSyntheticCampaignHandler(db(), db(), db(), []DraftTenant{cfg}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{draftPath, draftBody, 401}, {draftPath, `{"tenant":"bad"}`, 400}, {draftPath, "{}", 400},
		{draftPath + "/publish", draftBody, 405}, {draftPath + "/" + ctlCampaign + "/publish", draftBody, 404}, {"/admin/v1/campaigns", draftBody, 404},
	} {
		if w := draftRequest(t.Context(), h, "POST", tc.path, tc.body); w.Code != tc.status {
			t.Fatal(tc.path, w.Code)
		}
	}
}
