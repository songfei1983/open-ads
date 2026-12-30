package targeting

import (
	"slices"
	"strings"
	"time"
)

// Snapshot is normalized, authorized synthetic input supplied by trusted
// assembly only. Never decode it from the incoming bid. No subject field.
type Snapshot struct {
	Tenant, Opportunity ID
	Source              string
	From, Until         time.Time
	Values              map[string]string
	Weather             Forecast
}
type Forecast struct {
	Region, Profile string
	From, Until     time.Time
}
type Input struct {
	Scope       Scope
	Opportunity ID
	At          time.Time
	Signals     Snapshot
}

func current(at, start, end time.Time) bool {
	return !start.IsZero() && !at.Before(start) && at.Before(end)
}

func (i Input) value(dim string) string {
	s := i.Signals
	if s.Source != "synthetic" || i.Opportunity == (ID{}) || s.Opportunity != i.Opportunity || s.Tenant != i.Scope.Tenant || !current(i.At, s.From, s.Until) {
		return ""
	}
	v := s.Values[dim]
	switch dim {
	case "weather":
		w := s.Weather
		if !current(i.At, w.From, w.Until) || !supported("region", w.Region) || w.Region != s.Values["region"] {
			return ""
		}
		v = w.Profile
		fallthrough
	case "region":
		if !strings.HasPrefix(s.Values["region"], s.Values["country"]+"-") {
			return ""
		}
	case "version":
		if !strings.HasPrefix(v, s.Values["os"]+"/") {
			return ""
		}
	}
	if !supported(dim, v) {
		return ""
	}
	return v
}

// Match reads but does not retain its input. Any exclusion vetoes the match.
func (p Policy) Match(i Input) bool {
	if i.Scope != p.scope || len(p.rules) == 0 || i.At.IsZero() {
		return false
	}
	for key, values := range p.rules {
		kind, dim, _ := strings.Cut(key, ".")
		var hit bool
		if dim == "daypart" {
			local := i.At.In(p.zone)
			hit = slices.ContainsFunc(p.windows[kind], func(w window) bool { return w.contains(local) })
		} else {
			v := i.value(dim)
			if v == "" {
				return false
			}
			hit = slices.Contains(values, v)
		}
		if hit != (kind == "include") {
			return false
		}
	}
	return true
}

type window struct {
	day        time.Weekday
	start, end int
}

func parseWindow(raw string) (window, bool) {
	if len(raw) != 15 || raw[3] != ' ' || raw[9] != '-' {
		return window{}, false
	}
	start, a := time.Parse("15:04", raw[4:9])
	end, b := time.Parse("15:04", raw[10:])
	day := slices.Index([]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}, raw[:3])
	if a != nil || b != nil || day < 0 || start.Equal(end) {
		return window{}, false
	}
	return window{time.Weekday(day), minute(start), minute(end)}, true
}
func minute(t time.Time) int { return t.Hour()*60 + t.Minute() }
func (w window) contains(t time.Time) bool {
	m, day := minute(t), t.Weekday()
	if w.start < w.end {
		return day == w.day && w.start <= m && m < w.end
	}
	return day == w.day && m >= w.start || day == (w.day+1)%7 && m < w.end
}
