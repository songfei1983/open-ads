package http

import (
	_ "embed"
	"encoding/json"
	"net/http"

	"github.com/songfei1983/open-ads/identity/telemetry"
)

// handleBrowserTrace accepts the completed SDK timing for the propagated trace.
// Browsers send this as a small, fire-and-forget text/plain beacon.
func (s *Server) handleBrowserTrace(w http.ResponseWriter, r *http.Request) {
	var data struct {
		Parent string  `json:"traceparent"`
		Start  float64 `json:"start_ms"`
		End    float64 `json:"end_ms"`
		Status int     `json:"status"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	defer closeRequestBody(r.Body)
	if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !telemetry.RecordBrowserSpanContext(r.Context(), data.Parent, data.Start, data.End, data.Status) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

//go:embed sdk/openads-sdk.js
var sdkSource []byte

//go:embed sdk/openads-tag.js
var tagSource []byte

//go:embed sdk/openads-video.js
var videoSource []byte

func (s *Server) handleSDK(w http.ResponseWriter, r *http.Request) {
	// Only these public, credential-free static modules allow cross-origin imports.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	source := sdkSource
	switch r.URL.Path {
	case "/sdk/v1/openads-video.js":
		source = videoSource
	case "/sdk/v1/openads-tag.js":
		source = tagSource
	}
	if _, err := w.Write(source); err != nil {
		s.logger.DebugContext(r.Context(), "SSP SDK write failed", "error", err)
	}
}
