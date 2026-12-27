package snapshot

import (
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

func TestRecallMissAllocations(t *testing.T) {
	version := t.Name()
	previous := CurrentVersion()
	if err := Register(&Manifest{Version: version}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		manifestStore.Lock()
		defer manifestStore.Unlock()
		delete(manifestStore.byVersion, version)
		manifestStore.current = previous
	})

	// Bind the iterator once to isolate the posting lists from candidate copies.
	recall := Recall(version, "missing.test", domain.BannerSize{Width: 300, Height: 250}, nil)
	reject := func(Candidate) bool {
		t.Fatal("unexpected candidate on empty index")
		return false
	}
	if got := testing.AllocsPerRun(100, func() { recall(reject) }); got != 0 {
		t.Fatalf("recall miss allocated %v times, want 0", got)
	}
}
