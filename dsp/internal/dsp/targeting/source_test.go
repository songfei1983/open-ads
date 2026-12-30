package targeting

import (
	"encoding/json"
	"testing"
)

func TestWireCannotGrant(t *testing.T) {
	p := mustCompile(t, `{"version":1,"include.country":["US"]}`)
	raw, err := json.Marshal(map[string]any{"Signals": fixture().signals})
	if err != nil {
		t.Fatal(err)
	}
	forged := Input{At: instant, Scope: scope, Opportunity: ID{4}}
	if err = json.Unmarshal(raw, &forged); err != nil {
		t.Fatal(err)
	}
	if p.Match(forged) {
		t.Fatal("wire snapshot granted a country match")
	}
}
