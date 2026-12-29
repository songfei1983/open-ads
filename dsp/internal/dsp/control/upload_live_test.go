//go:build draftlive

package control

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/identity/rbac"
)

func (d *delegation) assetServer(t *testing.T, files *assets.FileStore, otherKey string) *httptest.Server {
	cfg, sessions := d.scopes()
	s := sessions[d.agent]
	s.Subject.Actor, s.Subject.Membership = rbac.ID{13}, rbac.ID{13}
	s.Subject.Kind, s.Subject.Organization = "advertiser", rbac.ID(raw(ctlCampaign))
	s.Grants = []rbac.Binding{{Role: "advertiser_operator", Scope: "advertiser", Target: s.Subject.Organization}}
	sessions[otherKey] = s
	h, err := NewSyntheticUploadHandler(d.iam, d.supply, d.demand, cfg, sessions, files)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func assetHTTP(t *testing.T, srv *httptest.Server, key, path string, data []byte, status int) string {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Actor", "forged")
	r.Header.Set("X-Tenant-ID", ctlTenant)
	r.Header.Set("Idempotency-Key", ctlCreative)
	res, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(res.Body)
	if closeErr := res.Body.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || res.StatusCode != status || bytes.Contains(body, []byte("as:")) {
		t.Fatalf("got %d want %d %s", res.StatusCode, status, body)
	}
	if status != 201 {
		return ""
	}
	item := map[string]string{}
	if err := json.Unmarshal(body, &item); err != nil || len(item) != 1 || len(item["id"]) != 32 {
		t.Fatal("invalid upload response")
	}
	return item["id"]
}

func (d *delegation) checkUploads(t *testing.T, want int) {
	t.Helper()
	owner, agent := rbac.ID{4}, rbac.ID{8}
	var total, valid, registry, outbox int
	err := d.demand.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM synthetic_upload_receipt),COUNT(*),
 (SELECT COUNT(*) FROM dsp_creative_asset_registry),(SELECT COUNT(*) FROM dsp_config_outbox)
 FROM synthetic_upload_receipt WHERE advertiser_id=? AND request_key=? AND
 ((actor_id=? AND tenant_id=? AND epoch=1) OR (actor_id=? AND tenant_id=? AND epoch=2))`, raw(ctlItem), raw(ctlCreative), owner[:], d.a[:], agent[:], d.b[:]).Scan(&total, &valid, &registry, &outbox)
	if err != nil || total != want || valid != want || registry != 0 || outbox != 0 {
		t.Fatal(err, total, valid, registry, outbox)
	}
}

func TestScopedUploadLive(t *testing.T) {
	d := openDelegation(t)
	actor := rbac.ID{13}
	draftSQL(t, d.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", d.b[:], actor[:])
	draftSQL(t, d.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", d.b[:], actor[:], actor[:], raw(ctlCampaign))
	draftSQL(t, d.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'advertiser_operator','advertiser',?)", d.b[:], actor[:], actor[:], raw(ctlCampaign))
	root, otherKey := t.TempDir(), rand.Text()+rand.Text()
	files := privateFiles(t, root)
	srv := d.assetServer(t, files, otherKey)
	other := strings.Replace(uploadPath, ctlItem, ctlCampaign, 1)
	data := uploadPNG(t, 8)
	assetHTTP(t, srv, d.agent, other, data, 404)
	assetHTTP(t, srv, d.finance, uploadPath, data, 404)
	draftSQL(t, d.demand, "CREATE TRIGGER deny_upload BEFORE INSERT ON synthetic_upload_receipt FOR EACH ROW SIGNAL SQLSTATE '45000'")
	assetHTTP(t, srv, d.agent, uploadPath, data, 503)
	d.checkUploads(t, 0)
	sum := sha256.Sum256(data)
	hash, tenant := hex.EncodeToString(sum[:]), hex.EncodeToString(d.b[:])
	if err := files.Verify(t.Context(), tenant, "as:"+tenant+":"+hash, hash); err != nil {
		t.Fatal(err)
	}
	assetHTTP(t, srv, d.agent, uploadPath+"/"+ctlCreative+"/verify", nil, 404)
	for _, path := range []string{"/" + tenant + "/assets/" + hash[:2] + "/" + hash[2:4] + "/" + hash, uploadPath + "/" + hash, "/admin/v1/creative-assets/" + hash} {
		req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+d.agent)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Body.Close(); err != nil || res.StatusCode != 404 {
			t.Fatal("unexpected file access", err, res.StatusCode)
		}
	}
	draftSQL(t, d.demand, "DROP TRIGGER deny_upload")
	b := assetHTTP(t, srv, d.agent, uploadPath, data, 201)
	a := assetHTTP(t, srv, d.owner, uploadPath, data, 201)
	if a == b {
		t.Fatal("shared handle")
	}
	srv.Close()
	srv = d.assetServer(t, privateFiles(t, root), otherKey)
	if assetHTTP(t, srv, d.agent, uploadPath, data, 201) != b {
		t.Fatal("receipt replay")
	}
	assetHTTP(t, srv, d.agent, uploadPath, uploadPNG(t, 9), 409)
	verify := "/" + b + "/verify"
	assetHTTP(t, srv, d.agent, uploadPath+verify, nil, 204)
	assetHTTP(t, srv, d.owner, uploadPath+verify, nil, 404)
	assetHTTP(t, srv, otherKey, other+verify, nil, 404)
	d.vote(t, true)
	assetHTTP(t, srv, d.agent, uploadPath, data, 503)
	assetHTTP(t, srv, d.agent, uploadPath+verify, nil, 503)
	assetHTTP(t, srv, d.owner, uploadPath+"/"+a+"/verify", nil, 204)
	d.checkUploads(t, 2)
}
