//go:build draftlive && inventorylive

package control

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
)

func framePath(t *testing.T, adm string) string {
	t.Helper()
	_, rest, _ := strings.Cut(adm, `src="`)
	src, _, _ := strings.Cut(rest, `"`)
	u, err := url.Parse(src)
	if err != nil || !strings.HasPrefix(u.Path, "/render/v1/") {
		t.Fatal("missing frame")
	}
	return u.Path
}

func (f *mediaFlow) visit(t *testing.T, media, path string, want int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", f.server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+media)
	req.Header.Set("X-Supply-Key", f.key)
	if err := requestauth.SignRequest(req, nil, []byte(f.key), time.Now()); err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: f.server.Client().Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal("local navigation failed")
	}
	defer closeResource(res.Body)
	if res.StatusCode != want {
		t.Fatalf("navigation got %d want %d", res.StatusCode, want)
	}
	if want == 302 {
		u, err := res.Location()
		if err != nil || len(u.Query().Get("oa_click")) != 32 {
			t.Fatal("missing click reference")
		}
		return u.Query().Get("oa_click")
	}
	if want != 200 {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 65536))
	_, rest, _ := strings.Cut(string(b), `<a href="`)
	link, _, _ := strings.Cut(rest, `"`)
	if err != nil || !strings.HasPrefix(link, "/click/v1/") {
		t.Fatal("missing link")
	}
	return link
}

func (f *mediaFlow) verifyClick(t *testing.T, p *workerProbe, c deliveryCase, path string) string {
	t.Helper()
	ref := f.visit(t, c.media, path, 302)
	if f.visit(t, c.media, path, 302) != ref {
		t.Fatal("unstable replay")
	}
	plan := c.d.plan
	var n int
	err := p.supply.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM ssp_click c JOIN ssp_delivery_event e ON e.tenant_id=c.tenant_id AND e.source_event_key=c.impression_key JOIN ssp_billable_outbox o ON o.tenant_id=e.tenant_id AND o.event_id=e.event_id WHERE c.tenant_id=? AND e.publisher_id=? AND e.placement_id=? AND e.creative_id=? AND o.dsp_id=? AND o.status='delivered' AND c.click_ref=UNHEX(?)`, plan.Tenant[:], plan.Publisher[:], plan.Placement[:], plan.Asset[:], plan.Seat[:], ref).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("attributed clicks=%d err=%v", n, err)
	}
	checkSpend(t, p, plan, 1)
	f.payable(t, p, plan, "delivered")
	return ref
}
