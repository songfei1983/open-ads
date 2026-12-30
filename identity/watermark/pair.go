//go:build projectionlive && financeprojection

package watermark

// Pair binds independent source revisions to a single synthetic interval.
type Pair struct {
	Supply, Demand SealBinding
}

// Check compares a pinned pair with live source-authority metadata and a
// confirmed prefix cut. Callers must acquire these independently of the
// request. Confirmed alone never authorizes delivery or establishes maturity.
func (p Pair) Check(cut Cut, live Pair) State {
	s, d := p.Supply, p.Demand
	if s.Source != "ssp" || d.Source != "dsp" || s.Tenant != cut.Tenant || d.Tenant != cut.Tenant || s.Start != d.Start || s.End != d.End {
		return Unknown
	}
	if s.Tail != cut.Supply || d.Tail != cut.Demand || !s.Matches(live.Supply) || !d.Matches(live.Demand) {
		return Pending
	}
	return Confirmed
}
