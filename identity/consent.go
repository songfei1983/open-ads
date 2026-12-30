package identity

import (
	"regexp"
	"time"
)

// ConsentScope must be supplied independently by the authenticated caller.
type ConsentScope struct {
	Tenant           string `json:"tenant"`
	Purpose          string `json:"purpose"`
	Region           string `json:"region"`
	Provider         string `json:"provider"`
	SubjectRef       string `json:"subject_ref"`
	PolicyVersion    uint64 `json:"policy_version"`
	ConsentRevision  uint64 `json:"consent_revision"`
	DenyEpoch        uint64 `json:"deny_epoch"`
	Recipient        string `json:"recipient"`
	KeyID            string `json:"key_id"`
	RequestBinding   string `json:"request_binding"`
	NormalizedDigest string `json:"normalized_digest"`
}

// ConsentDecision represents unsigned v1 claims. Only DMP issues assertions.
type ConsentDecision struct {
	ConsentScope
	SchemaVersion uint64    `json:"schema_version"`
	Issuer        string    `json:"issuer"`
	Decision      string    `json:"decision"`
	IssuedAt      time.Time `json:"issued_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

var scopeToken = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,256}$`)
var consentDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s ConsentScope) validIdentityScope() bool {
	switch s.Purpose {
	case "brand_disclosure":
		if !s.validBrand() {
			return false
		}
	case "export":
		if !syntheticExport || s.Provider != "synthetic" || s.Region != "test" || s.Recipient != "local-export-preflight" {
			return false
		}
	case "audience_lookup", "audience_disclosure", "frequency", "measurement", "attribution":
	default:
		return false
	}
	for _, value := range []string{s.Tenant, s.Region, s.Provider, s.SubjectRef, s.Recipient, s.KeyID, s.RequestBinding} {
		if !scopeToken.MatchString(value) {
			return false
		}
	}
	return s.PolicyVersion > 0 && s.ConsentRevision > 0 && s.DenyEpoch > 0 && consentDigest.MatchString(s.NormalizedDigest)
}

// MatchesIdentityClaims checks only scope and time. It cannot authorize use:
// callers still need signature verification, mTLS and DMP admission/finalize.
func (d ConsentDecision) MatchesIdentityClaims(expected ConsentScope, now, upstreamExpiry time.Time) bool {
	if d.SchemaVersion != 1 || d.Issuer != "dmp" || d.Decision != "allow" || d.ConsentScope != expected || !expected.validIdentityScope() {
		return false
	}
	return !d.IssuedAt.IsZero() && !now.Before(d.IssuedAt) && now.Before(d.ExpiresAt) &&
		d.ExpiresAt.Sub(d.IssuedAt) <= time.Minute && !d.ExpiresAt.After(upstreamExpiry)
}
