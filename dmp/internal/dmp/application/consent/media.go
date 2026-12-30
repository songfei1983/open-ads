//go:build consentlive

package consent

import (
	"crypto/tls"
	"io"
	"net/http"
)

// MediaGate is mounted on a dedicated listener pinned to one SSP client.
// Only the digest of an independently provisioned synthetic request is accepted.
// An HTTP success is an acknowledgement, never a bearer grant or a label.
func (o *Outbound) MediaGate() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if o.lookup == nil || o.lookup.Purpose != "audience_lookup" || r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || len(r.TLS.VerifiedChains) == 0 || r.Method != http.MethodPost || r.RequestURI != "/internal/v1/media-lookup" {
			w.WriteHeader(403)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 65))
		if err != nil || string(raw) != o.lookup.NormalizedDigest || !o.deliverLookup(r) {
			w.WriteHeader(403)
			return
		}
		if o.next != nil && !o.disclose(r) {
			w.WriteHeader(403)
			return
		}
		w.WriteHeader(204)
	})
}
func (o *Outbound) deliverLookup(r *http.Request) bool {
	s, ctx := *o.lookup, r.Context()
	d, sig, err := o.a.Issue(ctx, s)
	if err != nil {
		return false
	}
	u, err := o.a.Admit(ctx, s, d, sig)
	if err != nil || o.a.Finalize(ctx, u) != nil {
		return false
	}
	return o.Send(ctx, u) == nil
}

// A second, freshly signed decision is required even after a successful match.
func (o *Outbound) disclose(r *http.Request) bool {
	dst := o.next
	if dst.a != o.a || dst.lookup == nil || len(dst.audienceKey) < 32 {
		return false
	}
	want := *o.lookup
	want.Purpose, want.Recipient = "audience_disclosure", "dsp-a"
	want.ConsentRevision, want.PolicyVersion = dst.lookup.ConsentRevision, dst.lookup.PolicyVersion
	return want == *dst.lookup && dst.deliverLookup(r)
}
