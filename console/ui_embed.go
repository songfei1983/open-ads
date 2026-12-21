//go:build consoleui

package main

import (
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed ui/dist/index.html ui/dist/assets
var bundle embed.FS

// The entry references hashed chunks, so a changed build has a new fingerprint.
var uiRevision = func() string {
	index, err := bundle.ReadFile("ui/dist/index.html")
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(index))
}()

func mountUI(mux *http.ServeMux, static http.Handler) {
	// Expose only the mutable report. Never serve old scripts from mounted directories.
	mux.Handle("GET /local-performance.json", static)
	for path, target := range map[string]string{
		"/{$}": "/ui/test", "/index.html": "/ui/test", "/ssp.html": "/ui/ssp",
		"/dsp.html": "/ui/dsp", "/dmp.html": "/ui/dmp",
		"/ledger.html": "/ui/ledger", "/performance.html": "/ui/performance",
	} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			dest := target
			if r.URL.RawQuery != "" {
				dest += "?" + r.URL.RawQuery
			}
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, dest, http.StatusTemporaryRedirect)
		})
	}

	mux.HandleFunc("GET /ui/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/ui/")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		switch name {
		case "", "overview", "test", "ssp", "dsp", "dmp", "ledger", "performance":
			name = "index.html"
			policy := "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; style-src 'self' 'unsafe-inline'"
			if r.URL.Path == "/ui/test" {
				// The portal also validates the chosen SSP and same-origin render URL.
				const sandbox = " https: http://127.0.0.1:* http://localhost:*"
				policy += "; connect-src 'self'" + sandbox + "; frame-src" + sandbox
				w.Header().Set("Referrer-Policy", "no-referrer")
			}
			w.Header().Set("Content-Security-Policy", policy)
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
