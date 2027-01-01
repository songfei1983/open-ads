// Package frequency plans synthetic calendar holds. It does not authorize
// identity access, reserve capacity, or authenticate SSP facts.
package frequency

import (
	"cmp"
	"errors"
	"slices"
	"time"
)

type ID [16]byte
type Level uint8

const (
	Advertiser Level = iota + 1
	Campaign
	LineItem
)

var ErrPlan = errors.New("unsafe frequency plan")

type Bid struct {
	Tenant                         ID
	Subject                        [32]byte
	Opportunity, Auction, Imp, Bid ID
}

type Limit struct {
	Level    Level
	Resource ID
	Cap      uint32
}

type Request struct {
	Bid
	Generation, PolicyVersion uint64
	Zone                      string
	Earliest, Deadline        time.Time
	Skew, Grace               time.Duration
	Limits                    []Limit
}

// Key intentionally excludes bid, generation, policy and limit. Zone changes
// require a separate migration fence before this planner can be used.
type Key struct {
	Tenant     ID
	Subject    [32]byte
	Level      Level
	Resource   ID
	Start, End time.Time
}

type HoldID struct {
	Bid
	Level    Level
	Resource ID
}

type Hold struct {
	ID                        HoldID
	Key                       Key
	Generation, PolicyVersion uint64
	Cap                       uint32
}

type Plan struct {
	from, until, pending time.Time
	holds                []Hold
}

func (p Plan) Holds() []Hold        { return slices.Clone(p.holds) }
func (p Plan) PendingAt() time.Time { return p.pending }

// Actual selects the one SSP acceptance window at each level. The grace
// period allows receipt propagation only, never a later first acceptance.
func (p Plan) Actual(accepted time.Time) ([]Hold, error) {
	if accepted.Before(p.from) || !accepted.Before(p.until) {
		return nil, ErrPlan
	}
	var actual []Hold
	for _, h := range p.holds {
		if !accepted.Before(h.Key.Start) && accepted.Before(h.Key.End) {
			actual = append(actual, h)
		}
	}
	return actual, nil
}

func (r Request) bound() bool {
	return r.Tenant != (ID{}) && r.Subject != ([32]byte{}) && r.Opportunity != (ID{}) && r.Auction != (ID{}) &&
		r.Imp != (ID{}) && r.Bid.Bid != (ID{}) && r.Generation != 0 && r.PolicyVersion != 0
}
func (r Request) valid() bool {
	return r.bound() && len(r.Limits) > 0 && len(r.Limits) <= 3 && r.Zone != "" && r.Zone != "Local" &&
		r.Earliest.Year() >= 1970 && r.Deadline.Year() < 9999 && r.Earliest.Before(r.Deadline) &&
		r.Skew >= 0 && r.Skew <= time.Hour && r.Grace >= 0 && r.Grace <= 24*time.Hour
}

type window struct{ start, end time.Time }

// Reject normalized or ambiguous midnight rather than inventing a boundary.
func midnight(day time.Time) (time.Time, error) {
	y, m, d := day.Date()
	mid := time.Date(y, m, d, 0, 0, 0, 0, day.Location())
	if mid.Day() != d || mid.Hour() != 0 || mid.Minute() != 0 || mid.Second() != 0 || mid.Add(-time.Nanosecond).Day() == d {
		return time.Time{}, ErrPlan
	}
	return mid.UTC(), nil
}

func (p Plan) windows(zone *time.Location) ([]window, error) {
	var out []window
	for cursor := p.from; cursor.Before(p.until); {
		local := cursor.In(zone)
		start, err := midnight(local)
		if err != nil {
			return nil, err
		}
		next := start.In(zone).AddDate(0, 0, 1)
		end, err := midnight(next)
		if err != nil || len(out) >= 2 || cursor.Before(start) || !cursor.Before(end) || end.Sub(start) > 25*time.Hour || end.Sub(start) < 23*time.Hour {
			return nil, ErrPlan
		}
		out = append(out, window{start, end})
		cursor = end
	}
	return out, nil
}

// Build is a control-plane operation on trusted inputs. Deadline must bound
// all possible token expiries, not merely the auction timeout.
func Build(r Request) (Plan, error) {
	if !r.valid() {
		return Plan{}, ErrPlan
	}
	loc, err := time.LoadLocation(r.Zone)
	if err != nil {
		return Plan{}, ErrPlan
	}
	p := Plan{from: r.Earliest.UTC().Add(-r.Skew), until: r.Deadline.UTC().Add(r.Skew)}
	p.pending = p.until.Add(r.Grace)
	days, err := p.windows(loc)
	if err != nil {
		return Plan{}, err
	}
	limits := slices.Clone(r.Limits)
	slices.SortFunc(limits, func(a, b Limit) int { return cmp.Compare(a.Level, b.Level) })
	for i, l := range limits {
		if l.Level < Advertiser || l.Level > LineItem || l.Resource == (ID{}) || l.Cap == 0 || (i > 0 && limits[i-1].Level == l.Level) {
			return Plan{}, ErrPlan
		}
		for _, day := range days {
			k := Key{r.Tenant, r.Subject, l.Level, l.Resource, day.start, day.end}
			p.holds = append(p.holds, Hold{HoldID{r.Bid, l.Level, l.Resource}, k, r.Generation, r.PolicyVersion, l.Cap})
		}
	}
	return p, nil
}
