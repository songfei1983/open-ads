package main

import (
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"testing"
)

func TestGrantSize(t *testing.T) {
	for _, tc := range []struct {
		daily int64
		dev   bool
		want  domain.Micros
	}{
		{100000000, true, 5000000}, {100000000, false, 30000000}, {1000000000, true, 30000000}, {0, true, 30000000}, {10000, true, 4200},
	} {
		if got := grantSize(domain.LineItem{DailyBudgetMicros: tc.daily}, 4200, tc.dev); got != tc.want {
			t.Fatalf("%+v: %d", tc, got)
		}
	}
}
