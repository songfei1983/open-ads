package main

import (
	"context"
	"crypto/rand"
	"embed"
	"fmt"
	"github.com/songfei1983/open-ads/identity/rbac"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed ui/src/style.css ui/synthetic/*
var publisherUI embed.FS

type publisherSeat struct {
	Publisher, Placement rbac.ID
	Bearer               string
	Expires              time.Time
}

// Caller provisions scoped SSP credentials. Only SSP can grant live access.
func newPublisherConsole(host string, ssp http.Handler, seats []publisherSeat) (http.Handler, []string, error) {
	if host == "" || ssp == nil || len(seats) == 0 || len(seats) > 32 {
		return nil, nil, rbac.ErrUnavailable
	}
	c := &syntheticConsole{host: host, inventory: ssp, tickets: map[string]browserGrant{}, sessions: map[string]browserGrant{}}
	keys := make([]string, len(seats))
	for i, s := range seats {
		if s.Publisher == (rbac.ID{}) || s.Placement == (rbac.ID{}) || len(s.Bearer) < 32 || strings.ContainsAny(s.Bearer, " \t\r\n") || !time.Now().Before(s.Expires) {
			return nil, nil, rbac.ErrHidden
		}
		if limit := time.Now().Add(2 * time.Minute); s.Expires.After(limit) {
			s.Expires = limit
		}
		keys[i] = rand.Text()
		c.tickets[keys[i]] = browserGrant{bearer: s.Bearer, until: s.Expires, placement: fmt.Sprintf("/admin/v2/publishers/%x/placements/%x", s.Publisher, s.Placement)}
	}
	return http.HandlerFunc(c.workspacePage), keys, nil
}

func (c *syntheticConsole) workspacePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		c.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; object-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.TLS == nil || r.Host != c.host || r.URL.RawPath != "" || r.URL.RawQuery != "" {
		w.WriteHeader(403)
		return
	}
	index := "ui/synthetic/index.html"
	script := "/publisher.js"
	if c.ownerMode {
		index = "ui/synthetic/owner.html"
		script = "/owner.js"
	} else if c.dsp != nil {
		index = "ui/synthetic/draft.html"
		script = "/draft.js"
	}
	file, ok := map[string]string{"/": index, script: "ui/synthetic" + script, "/publisher.css": "ui/synthetic/publisher.css", "/style.css": "ui/src/style.css"}[r.URL.Path]
	if !ok {
		w.WriteHeader(404)
		return
	}
	if file == "ui/src/style.css" {
		// Tailwind imports are resolved by Vite only in the full application.
		css, err := publisherUI.ReadFile(file)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "text/css")
		if _, err := w.Write([]byte(strings.TrimPrefix(string(css), `@import "tailwindcss";`))); err != nil {
			return
		}
		return
	}
	http.ServeFileFS(w, r, publisherUI, file)
}

func (c *syntheticConsole) placement(w http.ResponseWriter, r *http.Request, g browserGrant) {
	path, method, body := g.placement, "GET", ""
	switch r.URL.Path {
	case "/placement":
	case "/publish":
		version, err := strconv.ParseUint(r.Header.Get("X-Placement-Version"), 10, 64)
		if err != nil || version == 0 || len(r.Header.Values("X-Placement-Version")) != 1 {
			w.WriteHeader(400)
			return
		}
		method, path, body = "POST", path+"/publish", fmt.Sprintf(`{"version":%d}`, version)
	default:
		w.WriteHeader(404)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	if err != nil {
		w.WriteHeader(503)
		return
	}
	req.Header.Set("Authorization", "Bearer "+g.bearer)
	req.Header.Set("Content-Type", "application/json")
	c.inventory.ServeHTTP(w, req)
}
