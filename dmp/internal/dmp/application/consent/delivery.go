//go:build consentlive

package consent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Outbound sends only opaque synthetic tickets. Endpoints and both identities
// are fixed by the local harness, never by a request or redirect.
type Outbound struct {
	a               *Synthetic
	recipient, base string
	client          *http.Client
}

func (a *Synthetic) bind(recipient string, port int, server *x509.Certificate, client tls.Certificate) *Outbound {
	roots := x509.NewCertPool()
	roots.AddCert(server)
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{client}}}
	return &Outbound{a, recipient, fmt.Sprintf("https://127.0.0.1:%d/", port), &http.Client{Transport: tr, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (o *Outbound) Send(ctx context.Context, u Admission) error {
	s := u.expected
	if s.Recipient != o.recipient {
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
	if s.Tenant != o.a.authority.tenant || s.Recipient != o.recipient || !validSubject(s.SubjectRef) {
		return ErrDenied
	}
	return o.receipt(ctx, s, http.MethodGet)
}

func (o *Outbound) receipt(ctx context.Context, s identity.ConsentScope, method string) error {
	id := hex.EncodeToString(ticket(s))
	req, err := http.NewRequestWithContext(ctx, method, o.base+id, nil)
	if err != nil {
		return ErrPending
	}
	res, err := o.client.Do(req)
	if err != nil {
		return ErrPending
	}
	ids := res.Header.Values("X-Receipt-ID")
	if res.Body.Close() != nil || res.StatusCode != http.StatusNoContent || len(ids) != 1 || ids[0] != id {
		return ErrPending
	}
	return o.a.finish(ctx, s, "sending", "delivered")
}
