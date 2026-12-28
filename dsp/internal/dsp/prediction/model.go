// Package prediction evaluates versioned offline models without changing bids.
package prediction

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"os"
)

type regression struct {
	Bias    *float64            `json:"bias"`
	Weights map[string]*float64 `json:"weights"`
}

type Model struct {
	ctr, cvr regression
	tenant   string
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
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
		Tenant    string                `json:"tenant"`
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
	if d.Decode(&doc) != nil || d.Decode(new(any)) != io.EOF || !validModelTenant(doc.Schema, doc.Tenant) || doc.Feature != "placement_hex" || doc.Synthetic == nil || (*doc.Synthetic && !allowSynthetic) || len(doc.Models) != 2 {
		return nil, invalid
	}
	m := &Model{doc.Models["ctr"], doc.Models["cvr"], doc.Tenant}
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

// OpenShadow accepts only tenant-bound artifacts. Read once before serving.
func OpenShadow(path, digest, tenant string, development bool) (*Model, error) {
	if !validID(tenant) || path == "" || len(digest) != 64 {
		return nil, errors.New("incomplete configuration")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return nil, errors.New("invalid file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("open failed")
	}
	defer func() {
		if err := f.Close(); err != nil {
			slog.Debug("close shadow artifact", "error", err)
		}
	}()
	data, err := io.ReadAll(io.LimitReader(f, (16<<20)+1))
	if err != nil {
		return nil, errors.New("read failed")
	}
	m, err := Load(data, digest, development)
	if err != nil {
		return nil, err
	}
	if m.tenant != tenant {
		return nil, errors.New("tenant mismatch")
	}
	return m, nil
}

// Cold reports whether either task used its global prior.
func (m *Model) Cold(id string) bool { return m.ctr.Weights[id] == nil || m.cvr.Weights[id] == nil }

func validModelTenant(schema int, tenant string) bool {
	return schema == 1 && tenant == "" || schema == 2 && validID(tenant)
}
