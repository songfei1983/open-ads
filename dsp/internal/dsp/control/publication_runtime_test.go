package control

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/identity/rbac"
)

func runPublication(t *testing.T, fs *assets.FileStore, op, hash string, want int, steps ...dbCall) {
	t.Helper()
	iam := contractStore(t, tenantCall("SELECT t.epoch", int64(7), int64(7)), tenantCall("SELECT 1 FROM tenant", int64(1)))
	plan := make([]dbCall, 0, len(steps)+2)
	plan = append(plan, call("BEGIN"), tenantCall("FROM tenant_fence", int64(7)))
	demand := contractStore(t, append(plan, steps...)...)
	supply := contractStore(t)
	p := rbac.Principal{Tenant: rbac.ID(raw(ctlTenant)), Actor: rbac.ID{2}, Membership: rbac.ID{3}, Organization: rbac.ID(raw(ctlItem)), Kind: "advertiser", Epoch: 7}
	role := "advertiser_operator"
	if op == "approved" || op == "rejected" {
		role = "reviewer"
	}
	s := rbac.Session{Subject: p, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: role, Scope: "advertiser", Target: p.Organization}}}
	h, err := NewSyntheticPublicationHandler(iam.db, supply.db, demand.db, []DraftTenant{{p.Tenant, []rbac.ID{p.Organization}}}, map[string]rbac.Session{ctlCreative: s}, fs)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), "POST", draftPath+"/"+ctlCampaign+"/assets/"+ctlCreative+"/"+op, nil)
	r.Header.Set("Authorization", "Bearer "+ctlCreative)
	r.Header.Set("If-Match", `"1"`)
	r.Header.Set("Idempotency-Key", ctlCampaign)
	r.Header.Set("X-Asset-SHA256", hash)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatal(op, w.Code, want, w.Body.String())
	}
}

func TestPublicationContract(t *testing.T) {
	fs, m, data, _ := bannerFixture(t)
	sum := sha256.Sum256(data)
	lock := resourceCall("SELECT c.version,d.actor_id", ctlItem, int64(1), raw(ctlItem), raw(ctlCampaign), m.AssetRef, sum[:])
	lookup := "FROM synthetic_publish_receipt"
	review := "FROM synthetic_campaign_review"
	approved := tenantCall(review, raw(ctlItem), raw(ctlCreative), sum[:], "approved")
	rollback, commit := call("ROLLBACK"), call("COMMIT")
	runPublication(t, fs, "approved", m.SHA256, 204, lock, tenantCall(review), tenantCall("INSERT INTO synthetic_campaign_review"), commit)
	runPublication(t, fs, "approved", m.SHA256, 409, lock, approved, rollback)
	wrong := sha256.Sum256(nil)
	runPublication(t, fs, "approved", hex.EncodeToString(wrong[:]), 404, lock, rollback)
	runPublication(t, fs, "receipt", "", 404, lock, call(lookup), rollback)
	runPublication(t, fs, "publish", "", 409, lock, call(lookup, raw(ctlItem), 0), rollback)
	runPublication(t, fs, "publish", "", 202, lock, call(lookup, raw(ctlItem), 1), commit)
	runPublication(t, fs, "publish", "", 404, lock, call(lookup), tenantCall(review), rollback)
	self := rbac.ID{2}
	runPublication(t, fs, "publish", "", 404, lock, call(lookup), tenantCall(review, self[:], raw(ctlCreative), sum[:], "approved"), rollback)
	stale := resourceCall("SELECT c.version,d.actor_id", ctlItem, int64(2), raw(ctlItem), raw(ctlCampaign), m.AssetRef, sum[:])
	runPublication(t, fs, "publish", "", 409, stale, call(lookup), rollback)
	plan := []dbCall{lock, call(lookup), approved, resourceCall("FROM campaign", ctlCampaign, raw(ctlItem), "paused", contractDay, nil),
		resourceCall("FROM advertiser", ctlItem, "active"), tenantCall("INSERT INTO dsp_config_manifest_clock"), tenantCall("SELECT manifest_version", 1),
		tenantCall("SELECT c.status", "paused", "active", contractDay, nil), tenantCall("INSERT INTO dsp_published_config"), call("INSERT INTO dsp_config_outbox"),
		resourceCall("INSERT INTO synthetic_publish_receipt", ctlItem), commit}
	runPublication(t, fs, "publish", "", 202, plan...)
	plan[len(plan)-1] = commit.fail(errStorage)
	runPublication(t, fs, "publish", "", 503, plan...)
}
