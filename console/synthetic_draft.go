package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"github.com/songfei1983/open-ads/identity/rbac"
	"net/http"
	"regexp"
	"strings"
	"time"
)

type draftSeat struct {
	Advertiser   rbac.ID
	Role, Bearer string
	Expires      time.Time
}

// Role describes the provisioned workspace. DSP reauthorizes each call.
func newDraftConsole(host string, dsp http.Handler, seats []draftSeat) (http.Handler, []string, error) {
	return draftWorkspace(host, dsp, seats, false)
}
func draftWorkspace(host string, dsp http.Handler, seats []draftSeat, publication bool) (http.Handler, []string, error) {
	if host == "" || dsp == nil || len(seats) == 0 || len(seats) > 32 {
		return nil, nil, rbac.ErrUnavailable
	}
	c := &syntheticConsole{publicationMode: publication, host: host, dsp: dsp, tickets: map[string]browserGrant{}, sessions: map[string]browserGrant{}}
	keys := make([]string, len(seats))
	for i, s := range seats {
		if s.Advertiser == (rbac.ID{}) || len(s.Bearer) < 32 || strings.ContainsAny(s.Bearer, " \t\r\n") || !time.Now().Before(s.Expires) {
			return nil, nil, rbac.ErrHidden
		}
		switch s.Role {
		case "advertiser_operator", "agency_operator", "finance":
		default:
			return nil, nil, rbac.ErrHidden
		}
		if limit := time.Now().Add(2 * time.Minute); s.Expires.After(limit) {
			s.Expires = limit
		}
		keys[i] = rand.Text()
		c.tickets[keys[i]] = browserGrant{bearer: s.Bearer, until: s.Expires, role: s.Role, campaigns: fmt.Sprintf("/admin/v2/advertisers/%x/campaigns", s.Advertiser)}
	}
	return http.HandlerFunc(c.workspacePage), keys, nil
}

var draftID = regexp.MustCompile("^[0-9a-f]{32}$")

func (c *syntheticConsole) draft(w http.ResponseWriter, r *http.Request, g browserGrant) {
	if g.role != "advertiser_operator" && g.role != "agency_operator" {
		w.WriteHeader(404)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/private/") {
		c.privatePublication(w, r, g)
		return
	}
	method, path, body, key := "GET", g.campaigns, "", ""
	switch r.URL.Path {
	case "/draft":
		id := r.Header.Get("X-Draft-ID")
		if len(r.Header.Values("X-Draft-ID")) != 1 || !draftID.MatchString(id) {
			w.WriteHeader(400)
			return
		}
		path += "/" + id
	case "/draft/create":
		key = r.Header.Get("Idempotency-Key")
		start, err := time.Parse(time.RFC3339, r.Header.Get("X-Start"))
		if err != nil || len(r.Header.Values("X-Start")) != 1 || len(r.Header.Values("Idempotency-Key")) != 1 || !draftID.MatchString(key) || start.Nanosecond() != 0 {
			w.WriteHeader(400)
			return
		}
		method, body = "POST", fmt.Sprintf(`{"starts_at":"%s"}`, start.UTC().Format(time.RFC3339))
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
	if key != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
	}
	c.dsp.ServeHTTP(w, req)
}

// Only version-one paused drafts are exposed by the synthetic draft API.
// Review decisions are never forwarded from this workspace.
func (c *syntheticConsole) privatePublication(w http.ResponseWriter, r *http.Request, g browserGrant) {
	if !c.publicationMode {
		w.WriteHeader(404)
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if !draftID.MatchString(key) || len(r.Header.Values("Idempotency-Key")) != 1 {
		w.WriteHeader(400)
		return
	}
	path := strings.TrimSuffix(g.campaigns, "/campaigns") + "/assets"
	switch r.URL.Path {
	case "/private/upload":
		if r.ContentLength <= 0 || r.ContentLength > 10<<20 {
			w.WriteHeader(413)
			return
		}
	case "/private/publish", "/private/receipt":
		id, asset := r.Header.Get("X-Draft-ID"), r.Header.Get("X-Asset-ID")
		if !draftID.MatchString(id) || !draftID.MatchString(asset) || len(r.Header.Values("X-Draft-ID")) != 1 || len(r.Header.Values("X-Asset-ID")) != 1 || r.ContentLength != 0 {
			w.WriteHeader(400)
			return
		}
		path = g.campaigns + "/" + id + "/assets/" + asset + strings.TrimPrefix(r.URL.Path, "/private")
	default:
		w.WriteHeader(404)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", path, nil)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	req.Header.Set("Authorization", "Bearer "+g.bearer)
	req.Header.Set("Idempotency-Key", key)
	if r.URL.Path == "/private/upload" {
		req.Body, req.ContentLength = r.Body, r.ContentLength
	} else {
		req.Header.Set("If-Match", `"1"`)
	}
	c.dsp.ServeHTTP(w, req)
}
