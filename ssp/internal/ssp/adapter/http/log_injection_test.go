package http_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	adapterHTTP "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

func TestProductionJSONLogsKeepUntrustedValuesInOneRecord(t *testing.T) {
	// NewLogger captures stdout at construction. Restore the process stream
	// before invoking the handler; this test must not run in parallel.
	output, err := os.CreateTemp(t.TempDir(), "production-log-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeTestResource(t, output) })
	original := os.Stdout
	os.Stdout = output
	logger := observability.NewLogger("ssp", "INFO")
	os.Stdout = original

	// An encoded HTTP path is decoded by net/url before the access-log sink.
	payload := "\r\n{\"level\":\"ERROR\",\"forged\":true}\n\x1b[2J\t\\"
	path := "/untrusted/" + payload
	target := &url.URL{Scheme: "http", Host: "service.test", Path: path}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target.String(), nil)
	server := adapterHTTP.NewServer(&config.Config{}, logger)
	server.Handler().ServeHTTP(httptest.NewRecorder(), request)

	// The same production handler also encodes errors and context attributes
	// used by the management, internal API and auction failure logs.
	ctx := observability.WithRequestID(request.Context(), payload)
	observability.ContextLogger(ctx, logger).Error("request failed", "error", errors.New(payload))

	if _, err := output.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(output)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(raw, []byte{'\n'}) != 2 || bytes.ContainsAny(raw, "\r\x1b") {
		t.Fatalf("untrusted controls escaped their JSON string: %q", raw)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var access, failure map[string]any
	for _, record := range []*map[string]any{&access, &failure} {
		if err := decoder.Decode(record); err != nil {
			t.Fatalf("invalid JSON log record: %v; output=%q", err, raw)
		}
		if (*record)["forged"] != nil {
			t.Fatal("untrusted input created a top-level log attribute")
		}
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		t.Fatalf("unexpected extra log record: %v", err)
	}
	if access["msg"] != "http request" || access["route"] != path {
		t.Fatalf("access log did not preserve the path as data: %#v", access)
	}
	if failure["msg"] != "request failed" || failure["error"] != payload || failure["request_id"] != payload {
		t.Fatalf("error/context data escaped their attributes: %#v", failure)
	}
}
