//go:build measurementlive

// Command bidder hosts the real synthetic DSP entry on loopback for SSP tests.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"

	"github.com/songfei1983/open-ads/dsp/measurementtest"
	"github.com/songfei1983/open-ads/identity/schain"
)

type observation struct {
	Auction string
	Status  []int
	Reports []schain.Report
}
type response struct {
	http.ResponseWriter
	record func(int)
}

func (w response) WriteHeader(code int) {
	w.record(code)
	w.ResponseWriter.WriteHeader(code)
}

func run(in io.Reader, out, logs io.Writer) error {
	// One bounded JSON string configures the allowed chain. Each subsequent
	// "read" drains observations, including duplicates. EOF stops the server.
	lines := bufio.NewScanner(io.LimitReader(in, 16384))
	var allowed string
	if !lines.Scan() || json.Unmarshal(lines.Bytes(), &allowed) != nil {
		return errors.New("invalid chain configuration")
	}
	var mu sync.Mutex
	var seen observation
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	handler := measurementtest.Bidder(logger, strings.Repeat("k", 32), allowed, func(r schain.Report) {
		seen.Reports = append(seen.Reports, r)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if len(seen.Status) >= 16 {
			http.Error(w, "overflow", http.StatusTooManyRequests)
			return
		}
		seen.Auction = r.Header.Get("X-Request-ID")
		handler.ServeHTTP(response{w, func(code int) { seen.Status = append(seen.Status, code) }}, r)
	}))
	defer server.Close()
	enc := json.NewEncoder(out)
	if err := enc.Encode(server.URL); err != nil {
		return err
	}
	for lines.Scan() {
		if lines.Text() != "read" {
			return errors.New("invalid observation command")
		}
		mu.Lock()
		batch := seen
		seen = observation{}
		mu.Unlock()
		if err := enc.Encode(batch); err != nil {
			return err
		}
	}
	return lines.Err()
}

func main() {
	if run(os.Stdin, os.Stdout, os.Stderr) != nil {
		os.Exit(1)
	}
}
