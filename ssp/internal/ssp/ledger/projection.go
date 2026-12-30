//go:build projectionlive

package ledger

import "github.com/songfei1983/open-ads/identity/projection"

type Projector = projection.Projector

var ErrQuarantined = projection.ErrQuarantined

func (s *Store) SyntheticProjector(addr, password string) (*Projector, error) {
	return projection.New(s.db, s.tenantID, "ssp", addr, password)
}
