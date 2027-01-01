//go:build consentlive

package consent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/audience"
)

// Outbound supports opaque receipts and one fixed synthetic lookup profile. Endpoints and both identities
// are fixed by the local harness, never by a request or redirect.
type Outbound struct {
	frequencyBody   string
	brandBody       func(identity.ConsentScope) string
	next            *Outbound
	audienceKey     string
	lookup          *identity.ConsentScope
	a               *Synthetic
	recipient, base string
	client          *http.Client
}

func (a *Synthetic) bind(recipient string, port int, server *x509.Certificate, client tls.Certificate) *Outbound {
	roots := x509.NewCertPool()
	roots.AddCert(server)
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{client}}}
	return &Outbound{a: a, recipient: recipient, base: fmt.Sprintf("https://127.0.0.1:%d/", port), client: &http.Client{Transport: tr, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// bindLookup binds one trusted SSP contract to one immutable request grant.
// No caller-provided labels, consent strings or signatures are serialized.
func (a *Synthetic) bindLookup(s identity.ConsentScope, port int, server *x509.Certificate, client tls.Certificate) (*Outbound, error) {
	if s.Purpose != "audience_lookup" || s.Recipient != "ssp-a" || s.Tenant != a.authority.tenant || s.Provider != "partner" || s.Region != "test" {
		return nil, ErrDenied
	}
	if server == nil || port < 1 || port > 65535 {
		return nil, ErrDenied
	}
	o := a.bind(s.Recipient, port, server, client)
	o.lookup = &s
	o.base += "internal/v1/synthetic-lookup/"
	return o, nil
}

func (o *Outbound) Send(ctx context.Context, u Admission) error {
	s := u.expected
	if !o.matches(s) {
		return ErrDenied
	}
	if err := o.a.transition(ctx, u, true); err != nil {
		return err
	}
	var deadline time.Time
	err := o.a.db.QueryRowContext(ctx, "SELECT deadline FROM synthetic_handoff WHERE tenant=? AND subject_ref=? AND ticket=? AND state='sending'", s.Tenant, s.SubjectRef, ticket(s)).Scan(&deadline)
	if err != nil {
		return ErrPending
	}
	send, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	return o.receipt(send, s, http.MethodPost)
}

// Reconcile permits only receipt lookup, even after withdrawal or expiry.
func (o *Outbound) Reconcile(ctx context.Context, s identity.ConsentScope) error {
	if !o.matches(s) || s.Tenant != o.a.authority.tenant || !validSubject(s.SubjectRef) {
		return ErrDenied
	}
	if s.Purpose == "brand_disclosure" || s.Purpose == "frequency" {
		var one int
		err := o.a.db.QueryRowContext(ctx, "SELECT 1 FROM synthetic_handoff WHERE tenant=? AND subject_ref=? AND ticket=? AND state IN ('sending','delivered')", s.Tenant, s.SubjectRef, ticket(s)).Scan(&one)
		if err != nil {
			return ErrDenied
		}
	}
	return o.receipt(ctx, s, http.MethodGet)
}

func (o *Outbound) receipt(ctx context.Context, s identity.ConsentScope, method string) error {
	id := hex.EncodeToString(ticket(s))
	req, err := http.NewRequestWithContext(ctx, method, o.base+id, nil)
	if err != nil {
		return ErrPending
	}
	if o.lookup != nil && method == http.MethodPost {
		label := `{"segments":[{"id":"synthetic-sports"}]}`
		switch s.Purpose {
		case "frequency":
			label = o.frequencyBody
		case "brand_disclosure":
			label = o.brandBody(s)
		case "audience_disclosure":
			label = `{"data":[{"id":"openads-dmp","segment":[{"id":"synthetic-sports"}]}]}`
			req.Header.Set(audience.Header, audience.Sign(o.audienceKey, s.Tenant, []byte(label), time.Now()))
		}
		req.Header.Set("Content-Type", "application/json")
		req.Body = io.NopCloser(strings.NewReader(label))
		req.ContentLength = int64(len(label))
	}
	res, err := o.client.Do(req)
	if err != nil {
		return ErrPending
	}
	ids := res.Header.Values("X-Receipt-ID")
	if res.Body.Close() != nil || res.StatusCode != http.StatusNoContent || len(ids) != 1 || ids[0] != id {
		return ErrPending
	}
	// A recovered receipt proves delivery only. It cannot trigger a later
	// disclosure, and an opaque ticket never proves label matching.
	if o.lookup != nil && s.Purpose == "audience_lookup" && method == http.MethodPost {
		return o.a.finish(ctx, s, "sending", "matched")
	}
	return o.a.finish(ctx, s, "sending", "delivered")
}

func (o *Outbound) matches(s identity.ConsentScope) bool {
	if s.Recipient != o.recipient || (o.lookup != nil && s != *o.lookup) {
		return false
	}
	if s.Purpose == "frequency" || o.frequencyBody != "" {
		return s.Purpose == "frequency" && o.lookup != nil && o.frequencyBody != ""
	}
	if s.Purpose == "brand_disclosure" {
		return o.lookup != nil && o.brandBody != nil && o.brandBody(s) != ""
	}
	return o.brandBody == nil
}
