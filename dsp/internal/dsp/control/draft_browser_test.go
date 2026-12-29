//go:build draftlive && draftbrowser

package control

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"github.com/songfei1983/open-ads/identity/rbac"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestDelegatedBrowser(t *testing.T) {
	d := openDelegation(t)
	d.runBrowser(t, d.server.URL, "", func() { d.vote(t, true) })
	d.verify(t)
}
func (d *delegation) runBrowser(t *testing.T, origin, image string, checkpoint func()) {
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("SYNTHETIC_CONSOLE_TEST"), "-test.run=^TestDraftBrowser$")
	cmd.Dir = "../../../../console"
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	send := json.NewEncoder(in)
	if err := send.Encode([]string{origin, ctlItem, d.owner, d.agent, d.finance, image}); err != nil {
		t.Fatal(err)
	}
	var revoke bool
	if err := json.NewDecoder(out).Decode(&revoke); err != nil || !revoke {
		t.Fatal("browser did not reach revoke", err)
	}
	checkpoint()
	if err := send.Encode(true); err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(os.Stdout, out); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationBrowser(t *testing.T) {
	d := openDelegation(t)
	d.reviewers(t)
	files := privateFiles(t, t.TempDir())
	review := d.publisher(t, files)
	upload := d.assetServer(t, files, rand.Text()+rand.Text())
	mux := http.NewServeMux()
	mux.Handle("POST /admin/v2/advertisers/{advertiser}/assets", upload.Config.Handler)
	mux.Handle("POST /admin/v2/advertisers/{advertiser}/campaigns/{campaign}/assets/{asset}/{operation}", review.srv.Config.Handler)
	mux.Handle("/", d.server.Config.Handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	image := base64.StdEncoding.EncodeToString(uploadPNG(t, 8))
	d.runBrowser(t, srv.URL, image, func() {
		d.counts(t, 0)
		for key, id := range map[string]rbac.ID{review.reviewerA: d.a, review.reviewerB: d.b} {
			var campaign, asset []byte
			err := d.demand.QueryRowContext(t.Context(), `SELECT c.campaign_id,u.asset_id FROM synthetic_campaign_receipt c
 JOIN synthetic_upload_receipt u ON c.tenant_id=u.tenant_id AND c.advertiser_id=u.advertiser_id WHERE c.tenant_id=?`, id[:]).Scan(&campaign, &asset)
			if err != nil {
				t.Fatal(err)
			}
			// Only attest the known synthetic PNG, never trust a browser-supplied digest.
			review.post(t, key, draftPath+"/"+hex.EncodeToString(campaign)+"/assets/"+hex.EncodeToString(asset)+"/approved", 204)
		}
	})
	d.counts(t, 2)
}
