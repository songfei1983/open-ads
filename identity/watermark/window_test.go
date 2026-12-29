//go:build projectionlive && financeprojection

package watermark

import (
	"testing"
	"time"
)

func TestWindow(t *testing.T) {
	if _, status := Read(t.Context(), nil, nil, "invalid"); status != Unknown {
		t.Fatal("untrusted input")
	}
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(7 * 24 * time.Hour)
	cut := Cut{Tenant: "00000000000000000000000000000001", Supply: 1, Demand: 2}
	w := Window{Cut: cut, Click: start, AsOf: end, SupplyThrough: end, DemandThrough: end}
	if w.Check(cut, true) != Ready {
		t.Fatal("closed UTC window")
	}
	if w.Check(cut, false) != Unknown {
		t.Fatal("withdrawn")
	}
	for _, change := range []func(*Window){
		func(x *Window) { x.AsOf = end.Add(-time.Microsecond) },
		func(x *Window) { x.SupplyThrough = time.Time{} },
		func(x *Window) { x.DemandThrough = end.Add(-time.Microsecond) },
		func(x *Window) { x.Cut.Supply++ },
		func(x *Window) { x.Cut.Demand++ },
		func(x *Window) { x.Cut.Tenant = "00000000000000000000000000000002" },
		func(x *Window) { x.Click = time.Time{} },
	} {
		x := w
		change(&x)
		if x.Check(cut, true) == Ready {
			t.Fatal("incomplete window")
		}
	}
	if w.Check(Cut{}, true) == Ready {
		t.Fatal("unconfirmed")
	}
}
