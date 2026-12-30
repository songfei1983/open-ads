//go:build measurementlive

package schain

import (
	"encoding/json"
	"strings"
)

// Banner constructs the entire synthetic contextual profile from scratch.
// Only an exact preconfigured chain may cross this supply/seat boundary.
func (r Report) Banner(id string, w, h int, allowed string) ([]byte, error) {
	if len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" || w <= 0 || h <= 0 {
		return nil, errInvalid
	}
	bid := map[string]any{"id": id, "imp": []any{map[string]any{"id": "1", "banner": map[string]int{"w": w, "h": h}}}}
	if r.Chain != nil {
		b, err := json.Marshal(r.Chain)
		if err != nil {
			return nil, err
		}
		if string(b) == allowed {
			bid["source"] = map[string]any{"schain": r.Chain}
		}
	}
	return json.Marshal(bid)
}
