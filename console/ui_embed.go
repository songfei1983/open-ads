//go:build consoleui

package main

import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed ui/dist/index.html ui/dist/assets
var bundle embed.FS

func mountUI(mux *http.ServeMux) {
	mux.HandleFunc("GET /ui/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/ui/")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		switch name {
		case "", "overview":
			name = "index.html"
			w.Header().Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; style-src 'self' 'unsafe-inline'")
		default:
			if !strings.HasPrefix(name, "assets/") || strings.Count(name, "/") != 1 {
				http.NotFound(w, r)
				return
			}
		}
		file := "ui/dist/" + name
		if _, err := fs.Stat(bundle, file); err != nil {
			http.NotFound(w, r)
			return
		}
		if name == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, bundle, file)
	})
}
