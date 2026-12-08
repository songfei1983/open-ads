package auction

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"
)

func TestNoticeErrorsNeverLogReservationURL(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "deadline", err: context.DeadlineExceeded},
		{name: "canceled", err: context.Canceled},
		{name: "transport", err: errors.New("private-ref-token")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			engine := &Engine{Logger: slog.New(slog.NewJSONHandler(&output, nil))}
			engine.observeNotice(false, "safe-notice-id", &url.Error{
				Op: "Get", URL: "https://dsp.test/loss/bid?ref=private-ref-token", Err: tc.err,
			})
			text := output.String()
			if strings.Contains(text, "private-ref-token") || strings.Contains(text, "https://") {
				t.Fatal("notice error exposed a reservation URL")
			}
			if !strings.Contains(text, "error_class") || !strings.Contains(text, "safe-notice-id") {
				t.Fatal("notice error lost safe diagnostic fields")
			}
		})
	}
}
