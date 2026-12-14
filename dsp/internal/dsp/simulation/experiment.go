package simulation

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"
)

// Experiment is for offline synthetic units only. Weights are basis points.
type Experiment struct {
	ID               string
	Fixed, CPA, ROAS int
}

func (e Experiment) assign(events []Opportunity) ([]string, error) {
	for _, w := range []int{e.Fixed, e.CPA, e.ROAS} {
		if w <= 0 || w > 10000 {
			return nil, errors.New("invalid arm weight")
		}
	}
	if e.Fixed+e.CPA+e.ROAS != 10000 || strings.TrimSpace(e.ID) == "" || strings.ContainsRune(e.ID, 0) {
		return nil, errors.New("invalid experiment")
	}
	result := make([]string, len(events))
	for i, o := range events {
		if strings.TrimSpace(o.Unit) == "" {
			return nil, errors.New("missing synthetic unit")
		}
		digest := sha256.Sum256([]byte(e.ID + "\x00" + o.Unit))
		bucket := binary.BigEndian.Uint64(digest[:8]) % 10000
		switch {
		case bucket < uint64(e.Fixed):
			result[i] = "fixed"
		case bucket < uint64(e.Fixed+e.CPA):
			result[i] = "cpa"
		default:
			result[i] = "roas"
		}
	}
	return result, nil
}
