//go:build loadpair

package loadcheck

import (
	"testing"
	"time"
)

func TestPercentiles(t *testing.T) {
	v := make([]time.Duration, 100)
	for i := range v {
		v[i] = time.Duration(100-i) * time.Microsecond
	}
	if got := Summary(v); got != "50/95/99" || v[0] != 100*time.Microsecond {
		t.Fatal(got)
	}
	if got := Summary([]time.Duration{2 * time.Microsecond}); got != "2/2/2" {
		t.Fatal(got)
	}
}
func TestSchedule(t *testing.T) {
	seen := make([]int, 20)
	s := Run(len(seen), func(i int) { seen[i]++ })
	for i, n := range seen {
		if n != 1 || s.Elapsed[i] < s.Service[i] {
			t.Fatal(i, n)
		}
	}
	if s.Wall < 160*time.Millisecond {
		t.Fatal(s.Wall)
	}
}
