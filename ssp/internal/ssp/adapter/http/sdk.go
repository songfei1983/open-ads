package http

import (
	_ "embed"
	"net/http"
)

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
	if r.URL.Path == "/sdk/v1/openads-video.js" {
		_, _ = w.Write(videoSource)
		return
	}
	if r.URL.Path == "/sdk/v1/openads-tag.js" {
		_, _ = w.Write(tagSource)
		return
	}
	_, _ = w.Write(sdkSource)
}
