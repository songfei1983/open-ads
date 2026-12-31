//go:build frequencylive

// Package frequencyproof fixes the synthetic SSP terminal wire contract.
// All times are UTC Unix nanoseconds. No subject or raw token crosses the port.
package frequencyproof

import (
	"bytes"
	"crypto/ed25519"
	"encoding/binary"
)

type ID = [16]byte
type Digest = [32]byte
type Route struct {
	Issuer, Seat, Tenant, Opportunity, Auction, Imp, Bid ID
	Hold                                                 Digest
	Generation, Policy                                   uint64
	Latest, Upper                                        int64
}
type Scope struct {
	Route
	Source, Binding, Claims Digest
	Deadline                int64
}
type Fact struct {
	Scope
	Kind  uint8
	Event ID
	At    int64
}

const (
	Accepted = 1
	Absent   = 2
	domain   = "openads/frequency/terminal/v1/Ed25519\x00"
)

func (f Fact) Input() []byte {
	b, err := binary.Append([]byte(domain), binary.BigEndian, f)
	if err != nil {
		return nil
	}
	return b
}
func (f Fact) valid() bool {
	for _, v := range []ID{f.Issuer, f.Seat, f.Tenant, f.Opportunity, f.Auction, f.Imp, f.Bid, f.Event} {
		if v == (ID{}) {
			return false
		}
	}
	for _, v := range []Digest{f.Source, f.Binding, f.Claims, f.Hold} {
		if v == (Digest{}) {
			return false
		}
	}
	if f.Policy == 0 || f.Generation == 0 || f.Latest <= 0 || f.Latest >= f.Deadline || f.Deadline > f.Upper {
		return false
	}
	return (f.Kind == Accepted && f.At > 0 && f.At < f.Deadline) || (f.Kind == Absent && f.At >= f.Deadline)
}

// Verify requires an independently pinned registration and public key.
func Verify(key ed25519.PublicKey, s Scope, b []byte) (Fact, bool) {
	var f Fact
	n := len(domain) + binary.Size(f)
	if len(key) != ed25519.PublicKeySize || len(b) != n+ed25519.SignatureSize || !bytes.HasPrefix(b, []byte(domain)) || !ed25519.Verify(key, b[:n], b[n:]) {
		return Fact{}, false
	}
	if _, err := binary.Decode(b[len(domain):n], binary.BigEndian, &f); err != nil || f.Scope != s || !f.valid() {
		return Fact{}, false
	}
	return f, true
}
