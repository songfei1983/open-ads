//go:build consentlive && qualitylive

package consent

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Only the fixture's UTC cut-off survives outside the isolated databases.
// Each phase starts new test processes, signing keys and peer certificates.
func restartBrand(t *testing.T) (*Synthetic, Brand, identity.ConsentScope) {
	t.Helper()
	sec, err := strconv.ParseInt(os.Getenv("BRAND_FIXTURE_END"), 10, 64)
	must(t, err)
	a, _, item, _ := brandFixture(t, "restart")
	item.Until = time.Unix(sec, 0).UTC()
	s, err := a.BrandScope(item)
	must(t, err)
	return a, item, s
}

func TestBrandUncertain(t *testing.T) {
	ctx := t.Context()
	a, item, s := restartBrand(t)
	dst := brandPeer(t, a, item, s, true)
	u := brandAdmission(t, a, item, s)
	must(t, a.Finalize(ctx, u))
	if !errors.Is(dst.Send(ctx, u), ErrPending) {
		t.Fatal("missing uncertainty")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	if dst.Send(ctx, u) == nil {
		t.Fatal("reused admission")
	}
	drained(t, a, s, false)
}

type brandTraffic struct {
	http.RoundTripper
	methods []string
}

func (b *brandTraffic) RoundTrip(r *http.Request) (*http.Response, error) {
	b.methods = append(b.methods, r.Method)
	return b.RoundTripper.RoundTrip(r)
}

func TestBrandRecovery(t *testing.T) {
	ctx := t.Context()
	a, item, s := restartBrand(t)
	drained(t, a, s, false)
	requireDenied(t, a, s)
	dst := brandPeer(t, a, item, s, false)
	calls := &brandTraffic{RoundTripper: dst.client.Transport}
	dst.client.Transport = calls
	wrong := s
	wrong.RequestBinding = "other"
	if !errors.Is(dst.Reconcile(ctx, wrong), ErrDenied) || len(calls.methods) != 0 {
		t.Fatal("unrelated lookup")
	}
	for i := 0; i < 2; i++ {
		must(t, dst.Reconcile(ctx, s))
	}
	drained(t, a, s, true)
	if a.GrantBrand(ctx, item, item.Until) == nil {
		t.Fatal("revived grant")
	}
	requireDenied(t, a, s)
	if len(calls.methods) != 2 || calls.methods[0] != http.MethodGet || calls.methods[1] != http.MethodGet {
		t.Fatal("not lookup only")
	}
}
