package securehttp

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// AccessLevel keeps slow calls, non-2xx responses and control-plane traffic
// visible at INFO. Per-request counters are independent of the log level.
func AccessLevel(path string, status int, elapsed time.Duration) slog.Level {
	if status < http.StatusOK || status >= http.StatusMultipleChoices || elapsed >= 50*time.Millisecond {
		return slog.LevelInfo
	}
	switch path {
	case "/openrtb2/bid", "/openrtb2/auction", "/sdk/v1/ad-requests", "/sdk/v1/impressions", "/sdk/v1/viewability":
		return slog.LevelDebug
	}
	if strings.HasPrefix(path, "/rtb/v1/win/") || strings.HasPrefix(path, "/rtb/v1/loss/") || strings.HasPrefix(path, "/rtb/v1/billable/") {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}
