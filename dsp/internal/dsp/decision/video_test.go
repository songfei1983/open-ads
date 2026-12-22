package decision

import "testing"

func TestMatchesVideo(t *testing.T) {
	r := &VideoRequest{Width: 640, Height: 360, MinSeconds: 5, MaxSeconds: 30, MIMEs: []string{"video/mp4"}, Protocols: []int{13}}
	if !MatchesVideo(r, 640, 360, 15, "video/mp4") {
		t.Fatal("expected match")
	}
	for _, c := range []struct {
		w, h, d int
		mime    string
	}{{320, 360, 15, "video/mp4"}, {640, 360, 31, "video/mp4"}, {640, 360, 15, "image/png"}} {
		if MatchesVideo(r, c.w, c.h, c.d, c.mime) {
			t.Fatal("unexpected match")
		}
	}
}
