//go:build !consoleui

package main

import "net/http"

// Vite serves /ui/ separately in development. Plain Go builds need no Node toolchain.
func mountUI(*http.ServeMux) {}
