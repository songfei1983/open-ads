//go:build !consoleui

package main

import "net/http"

// Vite serves /ui/ separately in development. Plain Go builds need no Node toolchain.
const uiRevision = ""

func mountUI(mux *http.ServeMux, static http.Handler) { mux.Handle("/", static) }
