//go:build consentlive && frequencylive

package consent

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Frequency is trusted local DMP configuration for one synthetic opportunity.
// Subject is an opaque DMP reference, never a user-supplied identifier.
type Frequency struct {
	Subject, Hold                       [32]byte
	Seat, Opportunity, Auction, Imp     [16]byte
	Generation, Policy, Revision, Epoch uint64
	Until                               time.Time
}

// FrequencyScope keeps the withdrawal key stable across seat and opportunity
// changes. Only the seat-specific pseudonym is intended for future delivery.
func (a *Synthetic) FrequencyScope(f Frequency) (identity.ConsentScope, error) {
	var s identity.ConsentScope
	for _, v := range [][16]byte{f.Seat, f.Opportunity, f.Auction, f.Imp} {
		if v == ([16]byte{}) {
			return s, ErrDenied
		}
	}
	if f.Hold == ([32]byte{}) || f.Subject == ([32]byte{}) || f.Generation == 0 || f.Policy == 0 || f.Revision == 0 || f.Epoch == 0 || f.Until.Year() < 1970 || f.Until.Year() > 2261 || f.Until.Nanosecond()%1000 != 0 {
		return s, ErrDenied
	}
	s = identity.ConsentScope{Tenant: a.authority.tenant, Provider: "synthetic", Region: "test", Recipient: fmt.Sprintf("dsp-%x", f.Seat), Purpose: "frequency", KeyID: a.authority.keyID, PolicyVersion: f.Policy, ConsentRevision: f.Revision, DenyEpoch: f.Epoch}
	s.SubjectRef = fmt.Sprintf("%x", f.Subject)
	s.RequestBinding = frequencyHash("request", fmt.Sprintf("%s/%s/%s/%x/%x/%x/%x/%d/%d/%d/%d/%d", s.Tenant, s.Recipient, s.SubjectRef, f.Opportunity, f.Auction, f.Imp, f.Hold, f.Generation, f.Policy, f.Revision, f.Epoch, f.Until.UnixMicro()))
	s.NormalizedDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(f.body(s))))
	return s, nil
}
func frequencyHash(domain, value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("open-ads/frequency/v1/"+domain+"\x00"+value)))
}

// GrantFrequency inserts an immutable, short-lived grant. No network route.
func (a *Synthetic) GrantFrequency(ctx context.Context, f Frequency) error {
	s, err := a.FrequencyScope(f)
	if err != nil || f.Until.After(a.authority.now().Add(time.Minute)) {
		return ErrDenied
	}
	return a.registerOpportunity(ctx, s, f)
}

// The only wire identity is a stable seat pseudonym. The subject, grant,
// signature and original auction fields stay inside the trusted assembly.
func (f Frequency) body(s identity.ConsentScope) string {
	ref := frequencyHash("seat", s.Tenant+"/"+s.Recipient+"/"+s.SubjectRef)
	return fmt.Sprintf(`{"purpose":"frequency","v":1,"ref":"%s","binding":"%s"}`, ref, s.RequestBinding)
}
func (a *Synthetic) bindFrequency(f Frequency, port int, server *x509.Certificate, client tls.Certificate) (*Outbound, error) {
	s, err := a.FrequencyScope(f)
	if err != nil || server == nil || port < 1 || port > 65535 || len(client.Certificate) == 0 {
		return nil, ErrDenied
	}
	o := a.bind(s.Recipient, port, server, client)
	o.lookup = &s
	o.frequencyBody = f.body(s)
	o.base += "internal/v1/synthetic-frequency/"
	return o, nil
}

// closeFrequency confirms the receiver tombstone. It never resolves
// an uncertain delivery or fabricates an acknowledgement.
func (o *Outbound) closeFrequency(ctx context.Context, s identity.ConsentScope) error {
	if s.Tenant != o.a.authority.tenant || s.Purpose != "frequency" || !o.matches(s) {
		return ErrDenied
	}
	var one int
	if o.a.db.QueryRowContext(ctx, `SELECT 1 FROM synthetic_consent c JOIN synthetic_frequency_grant g USING(tenant,subject_ref)
 WHERE tenant=? AND subject_ref=? AND c.denied=1 AND c.deny_epoch=g.deny_epoch+1
 AND g.deny_epoch=? AND g.scope_ticket=? AND g.body_digest=UNHEX(?)`, s.Tenant, s.SubjectRef, s.DenyEpoch, ticket(s), s.NormalizedDigest).Scan(&one) != nil {
		return ErrDenied
	}
	id := hex.EncodeToString(ticket(s))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, o.base+id, nil)
	if err != nil {
		return ErrDenied
	}
	res, err := o.client.Do(req)
	if err != nil {
		return ErrPending
	}
	if res.Body.Close() != nil || res.StatusCode != 204 || res.Header.Get("X-Closed-ID") != id || res.Header.Get("X-Closed-Digest") != s.NormalizedDigest {
		return ErrPending
	}
	return o.a.recordClose(ctx, s)
}

// completeFrequency returns success only for this immutable registration.
// A lost close acknowledgement may be queried by repeating the monotone PUT.
// Never infer delivery or cancellation from that acknowledgement.
func (o *Outbound) completeFrequency(ctx context.Context, s identity.ConsentScope) error {
	if err := o.closeFrequency(ctx, s); err != nil {
		return err
	}
	var one int
	if err := o.a.db.QueryRowContext(ctx, `SELECT 1 FROM synthetic_handoff WHERE tenant=? AND subject_ref=? AND ticket=? AND state IN ('delivered','cancelled')
 UNION SELECT 1 FROM synthetic_frequency_ack WHERE tenant=? AND subject_ref=? AND deny_epoch=? AND scope_ticket=?`, s.Tenant, s.SubjectRef, ticket(s), s.Tenant, s.SubjectRef, s.DenyEpoch+1, ticket(s)).Scan(&one); err != nil {
		return ErrPending
	}
	if done, err := o.a.Drained(ctx, s.SubjectRef); err != nil || !done {
		return ErrPending
	}
	return nil
}
