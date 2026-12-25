package control

import (
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

func TestPublicationStatus(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "paused stays paused", in: snapshot.StatusPaused, want: snapshot.StatusPaused},
		{name: "active stays active", in: snapshot.StatusActive, want: snapshot.StatusActive},
		{name: "draft becomes active on first publish", in: snapshot.StatusDraft, want: snapshot.StatusActive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := publicationStatus(tt.in); got != tt.want {
				t.Fatalf("publicationStatus(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
