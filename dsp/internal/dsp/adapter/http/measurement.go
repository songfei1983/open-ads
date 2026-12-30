//go:build measurementlive

package http

import (
	"bytes"
	"encoding/json"
	"github.com/songfei1983/open-ads/identity/schain"
)

// CheckSyntheticContext runs after seat authentication. Require byte-for-byte
// reconstruction so an extra identifier anywhere in the signed DTO is denied.
func (s *Server) CheckSyntheticContext(allowed string, observe func(schain.Report)) {
	s.checkContext = func(body []byte) bool {
		r, err := schain.Read(body)
		var dto struct {
			ID  string
			Imp []struct{ Banner struct{ W, H int } }
		}
		if err != nil || json.Unmarshal(body, &dto) != nil || len(dto.Imp) != 1 {
			return false
		}
		b := dto.Imp[0].Banner
		rebuilt, err := r.Banner(dto.ID, b.W, b.H, allowed)
		if err != nil || !bytes.Equal(body, rebuilt) {
			return false
		}
		observe(r)
		return true
	}
}
