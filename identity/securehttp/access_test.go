package securehttp

import (
	"log/slog"
	"testing"
	"time"
)

func TestAccessLevel(t *testing.T) {
	for _, path := range []string{"/openrtb2/bid", "/sdk/v1/impressions", "/rtb/v1/loss/id"} {
		if AccessLevel(path, 204, time.Millisecond) != slog.LevelDebug {
			t.Errorf("fast call %s", path)
		}
		for _, status := range []int{301, 400, 500} {
			if AccessLevel(path, status, time.Millisecond) != slog.LevelInfo {
				t.Errorf("status %d for %s", status, path)
			}
		}
		if AccessLevel(path, 200, 50*time.Millisecond) != slog.LevelInfo {
			t.Errorf("slow request %s", path)
		}
	}
	if AccessLevel("/admin/v1/config", 200, 0) != slog.LevelInfo {
		t.Fatal("lost management access log")
	}
}
