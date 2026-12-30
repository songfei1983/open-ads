package identity

import (
	"crypto/ed25519"
	"fmt"
	"time"
)

// SigningInput returns domain-separated v1 bytes, or nil for invalid claims.
// All variable strings are single-line ASCII. Both timestamps are UTC.
func (d ConsentDecision) SigningInput() []byte {
	start, end := d.IssuedAt.UTC(), d.ExpiresAt.UTC()
	if start.Year() < 1 || end.Year() > 9999 || !d.MatchesIdentityClaims(d.ConsentScope, start, end) {
		return nil
	}
	return []byte(fmt.Sprintf("open-ads/consent/v1/Ed25519\n%d\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n%d\n%d\n%d\n%s\n%s\n%s\n%s\n%s\n%s\n",
		d.SchemaVersion, d.Issuer, d.Decision, d.Tenant, d.Purpose, d.Region, d.Provider, d.SubjectRef,
		d.PolicyVersion, d.ConsentRevision, d.DenyEpoch, d.Recipient, d.KeyID, d.RequestBinding, d.NormalizedDigest,
		start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano)))
}

// VerifySignature requires a trusted read-only DMP key set and independent
// request scope. It does not replace mTLS, online revocation or handoff checks.
func (d ConsentDecision) VerifySignature(keys map[string]ed25519.PublicKey, sig []byte, expected ConsentScope, now, upstreamExpiry time.Time) bool {
	key := keys[expected.KeyID]
	if len(key) != ed25519.PublicKeySize || !d.MatchesIdentityClaims(expected, now, upstreamExpiry) {
		return false
	}
	input := d.SigningInput()
	return input != nil && ed25519.Verify(key, input, sig)
}
