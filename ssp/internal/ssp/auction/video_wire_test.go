package auction

import (
	"encoding/json"
	"testing"
)

func TestVideoWireRequest(t *testing.T) {
	for _, media := range []string{"", "video"} {
		b, err := json.Marshal(buildWireRequest(Request{MediaType: media, Width: 640, Height: 360, VideoMinSeconds: 5, VideoMaxSeconds: 30}))
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Imp []map[string]json.RawMessage `json:"imp"`
		}
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatal(err)
		}
		if len(wire.Imp) != 1 {
			t.Fatal("expected one impression")
		}
		_, banner := wire.Imp[0]["banner"]
		_, video := wire.Imp[0]["video"]
		if video != (media == "video") || banner == video {
			t.Fatalf("unexpected impression: %s", b)
		}
	}
}
