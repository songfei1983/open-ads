package control

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestLegacyTargetingJSON(t *testing.T) {
	for _, raw := range []string{"{}", placement, `{"include_segments":["news"],"exclude_segments":["test"],"site_domains":["example.test","b.test"],"page_path_prefixes":["/news"],"banner_sizes":[{"w":300,"h":250}],"pace_daily":true}`} {
		var original, again Targeting
		if err := json.Unmarshal([]byte(raw), &original); err != nil || original.Validate() != nil {
			t.Fatal(raw)
		}
		encoded, err := encodeTargeting(original)
		if err != nil || json.Unmarshal(encoded, &again) != nil || !reflect.DeepEqual(original, again) {
			t.Fatal("changed targeting")
		}
	}
	// The new extension must never be ignored by an old reader.
	var old Targeting
	if err := json.Unmarshal([]byte(`{"version":1,"include.country":["US"]}`), &old); !errors.Is(err, ErrUnsupportedTargeting) {
		t.Fatal(err)
	}
	var response struct{ Code string }
	adminCall(t, NewHandler(nil, "test-admin"), "POST", "line-items", json.RawMessage(`{"targeting":{"version":1,"include.country":["US"]}}`), 400, &response)
	if response.Code != "invalid_request" {
		t.Fatal(response.Code)
	}
}
