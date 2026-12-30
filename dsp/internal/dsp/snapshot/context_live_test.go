//go:build targetinglive

package snapshot

import "testing"

func TestPreviewDetached(t *testing.T) {
	m := projection("a")
	rows, err := PreviewRanks(m)
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	m.LineItems["a"].SiteDomains[0] = "mutated"
	delete(m.Creatives, "a")
	if rows[0].Item.SiteDomains[0] != " News.Test. " || rows[0].Creatives["a"].ID != "a" {
		t.Fatal("aliased source")
	}
	if _, err = PreviewRanks(m); err == nil {
		t.Fatal("accepted missing creative")
	}
}
