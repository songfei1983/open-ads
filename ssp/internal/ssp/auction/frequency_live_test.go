//go:build frequencylive

package auction_test

import (
	"testing"
)

func TestPinnedImpression(t *testing.T) {
	for _, imp := range []string{"1", "expected"} {
		srv, _ := bidder(t, 2, func(m map[string]any) {
			m["seatbid"].([]any)[0].(map[string]any)["bid"].([]any)[0].(map[string]any)["impid"] = imp
		})
		m := manifestFor(endpoint("one", 1, srv.URL))
		r := request()
		if engine().Run(t.Context(), m, r).Filled != (imp == "1") {
			t.Fatal("default imp")
		}
		r.PinImpression("expected", "seat")
		if engine().Run(t.Context(), m, r).Filled != (imp == "expected") {
			t.Fatal("pinned imp")
		}
	}
}
