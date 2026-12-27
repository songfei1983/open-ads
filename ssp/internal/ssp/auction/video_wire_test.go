package auction

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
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

func TestVideoMarkupRequiresApprovedAsset(t *testing.T) {
	const vast = "<VAST/>"
	approved := snapshot.Creative{MIMEType: "video/mp4", AssetSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(vast)))}
	for _, tc := range []struct {
		media, markup string
		valid         bool
	}{
		{"video", vast, true}, {"video", "", false}, {"video", vast + " ", false}, {"banner", vast, false},
	} {
		var bid Bid
		ok := checkVideoMarkup(&bid, wireBid{AdM: tc.markup}, approved, tc.media)
		if ok != tc.valid || (ok && bid.VAST != vast) || (!ok && bid.VAST != "") {
			t.Errorf("%s %q: accepted=%v VAST=%q", tc.media, tc.markup, ok, bid.VAST)
		}
	}
}
