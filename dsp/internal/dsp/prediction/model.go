// Package prediction evaluates versioned offline models without changing bids.
package prediction

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
)

type regression struct {
	Bias    *float64            `json:"bias"`
	Weights map[string]*float64 `json:"weights"`
}

type Model struct {
	ctr, cvr regression
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (r regression) valid() bool {
	if r.Bias == nil || math.Abs(*r.Bias) > 50 || len(r.Weights) == 0 {
		return false
	}
	for k, v := range r.Weights {
		if !validID(k) || v == nil || math.Abs(*v) > 50 {
			return false
		}
	}
	return true
}

// Load checks the expected digest before decoding. Synthetic artifacts require explicit opt-in.
func Load(data []byte, digest string, allowSynthetic bool) (*Model, error) {
	var doc struct {
		Schema    int                   `json:"schema"`
		Feature   string                `json:"feature"`
		Synthetic *bool                 `json:"synthetic"`
		Models    map[string]regression `json:"models"`
	}
	invalid := errors.New("invalid prediction artifact")
	if len(data) > 16<<20 {
		return nil, invalid
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF || doc.Schema != 1 || doc.Feature != "placement_hex" || doc.Synthetic == nil || (*doc.Synthetic && !allowSynthetic) || len(doc.Models) != 2 {
		return nil, invalid
	}
	m := &Model{doc.Models["ctr"], doc.Models["cvr"]}
	if !m.ctr.valid() || !m.cvr.valid() {
		return nil, invalid
	}
	return m, nil
}

func (r regression) predict(id string) float64 {
	z := *r.Bias
	if w := r.Weights[id]; w != nil {
		z += *w
	}
	return 1 / (1 + math.Exp(-z))
}

// Score returns click probability and conditional purchase probability.
// Unseen placements use the training prior. Invalid inputs have no prediction.
func (m *Model) Score(id string) (ctr, cvr float64, ok bool) {
	if m == nil || m.ctr.Bias == nil || m.cvr.Bias == nil || !validID(id) {
		return 0, 0, false
	}
	return m.ctr.predict(id), m.cvr.predict(id), true
}
