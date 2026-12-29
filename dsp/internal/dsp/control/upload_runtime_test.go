package control

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/identity/rbac"
)

const uploadPath = "/admin/v2/advertisers/" + ctlItem + "/assets"

func uploadPNG(t *testing.T, width int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, width, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
func privateFiles(t *testing.T, dir string) *assets.FileStore {
	t.Helper()
	fs, err := assets.NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := fs.Close(); err != nil {
			t.Error(err)
		}
	})
	return fs
}

func uploadFixture(t *testing.T, files *assets.FileStore, steps ...dbCall) http.Handler {
	t.Helper()
	var auth []dbCall
	if len(steps) > 0 {
		auth = []dbCall{tenantCall("SELECT t.epoch", int64(7), int64(7)), tenantCall("SELECT 1 FROM tenant", int64(1))}
	}
	iam, supply, demand := contractStore(t, auth...), contractStore(t), contractStore(t, steps...)
	p := rbac.Principal{Tenant: rbac.ID(raw(ctlTenant)), Actor: rbac.ID{2}, Membership: rbac.ID{3}, Organization: rbac.ID(raw(ctlItem)), Kind: "advertiser", Epoch: 7}
	s := rbac.Session{Subject: p, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "advertiser_operator", Scope: "advertiser", Target: p.Organization}}}
	h, err := NewSyntheticUploadHandler(iam.db, supply.db, demand.db, []DraftTenant{{p.Tenant, []rbac.ID{p.Organization}}}, map[string]rbac.Session{ctlCreative: s}, files)
	if err != nil {
		t.Fatal(err)
	}
	return h
}
func TestUploadReceipt(t *testing.T) {
	files := privateFiles(t, t.TempDir())
	data := uploadPNG(t, 3)
	meta, err := files.Put(t.Context(), ctlTenant, bytes.NewReader(data), "")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hit := resourceCall("FROM synthetic_upload_receipt", ctlItem, raw(ctlCreative), meta.AssetRef, sum[:])
	miss := resourceCall("FROM synthetic_upload_receipt", ctlItem)
	insert := resourceCall("INSERT INTO synthetic_upload_receipt", ctlItem)
	for _, tc := range []struct {
		suffix string
		body   []byte
		tail   []dbCall
		status int
	}{
		{"", data, []dbCall{miss, insert, call("COMMIT")}, 201},
		{"", data, []dbCall{miss, insert.fail(errStorage), call("ROLLBACK")}, 503},
		{"", data, []dbCall{miss, insert, call("COMMIT").fail(errStorage)}, 503},
		{"", data, []dbCall{hit, call("COMMIT")}, 201},
		{"", uploadPNG(t, 4), []dbCall{hit, call("ROLLBACK")}, 409},
		{"/" + ctlCreative + "/verify", nil, []dbCall{hit, call("COMMIT")}, 204},
		{"/" + ctlCreative + "/verify", nil, []dbCall{miss, call("ROLLBACK")}, 404},
		{"", []byte("bogus"), []dbCall{miss, call("ROLLBACK")}, 422},
	} {
		steps := make([]dbCall, 0, 3+len(tc.tail))
		steps = append(steps, call("BEGIN"), tenantCall("FROM tenant_fence", int64(7)), resourceCall("FROM advertiser", ctlItem, int64(1)))
		h := uploadFixture(t, files, append(steps, tc.tail...)...)
		w := draftRequest(t.Context(), h, "POST", uploadPath+tc.suffix, string(tc.body))
		if w.Code != tc.status {
			t.Fatal(w.Code, tc.status, w.Body.String())
		}
	}
}
func TestUploadBoundary(t *testing.T) {
	h := uploadFixture(t, privateFiles(t, t.TempDir()))
	for _, tc := range []struct {
		path, key, token string
		status           int
	}{
		{uploadPath, "", "", 401}, {uploadPath, "", ctlCreative, 400},
		{uploadPath, ctlTenant, ctlCreative, 413},
		{uploadPath + "?x", ctlTenant, ctlCreative, 404},
		{uploadPath + "/bad/verify", "", ctlCreative, 404},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", tc.path, nil)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		r.Header.Set("Idempotency-Key", tc.key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatal(w.Code)
		}
	}
}
