package control

import (
	"encoding/json"
	"testing"
)

func TestAudienceTargeting(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"include_segments":["abc","demo-readers"],"exclude_segments":["other"]}`, true},
		{`{"include_segments":["abc"],"exclude_segments":["abc"]}`, false},
		{`{"include_segments":[""]}`, false},
		{`{"unknown":[]}`, false},
		{`{"pace_daily":true}`, true}, {`{"pace_daily":1}`, false},
	} {
		var spec Targeting
		if (json.Unmarshal([]byte(tc.body), &spec) == nil && spec.Validate() == nil) != tc.valid {
			t.Fatal(tc)
		}
	}
}
