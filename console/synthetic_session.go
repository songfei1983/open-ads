package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

const browserCookie = "__Host-openads-synthetic"

type browserGrant struct {
	campaigns, role            string
	bearer, organization, csrf string
	until                      time.Time
	placement                  string
}

type syntheticConsole struct {
	publicationMode   bool
	ownerMode         bool
	dsp               http.Handler
	host              string
	iam, inventory    http.Handler
	mu                sync.Mutex
	tickets, sessions map[string]browserGrant
}

// newSyntheticConsole runs only on an isolated TLS origin. Return one short-lived
// ticket per provisioned human to the trusted test harness, never via a route.
func newSyntheticConsole(host string, db *sql.DB, people []rbac.Session) (*syntheticConsole, []string, error) {
	if host == "" || strings.ContainsAny(host, "/\\@?# \t\r\n") || db == nil || len(people) == 0 || len(people) > 32 {
		return nil, nil, rbac.ErrUnavailable
	}
	c := &syntheticConsole{host: host, tickets: map[string]browserGrant{}, sessions: map[string]browserGrant{}}
	keys := make([]string, len(people))
	credentials := map[string]rbac.Session{}
	for i, s := range people {
		p := s.Subject
		if p.Service || !time.Now().Before(s.Expires) {
			return nil, nil, rbac.ErrUnauthenticated
		}
		// Restrict even the in-process credential to a single read grant.
		if len(s.Grants) != 1 || s.Grants[0].Role != "readonly" || !rbac.Eligible(p, s.Grants[0], "organization", p.Organization, "organization.read") {
			return nil, nil, rbac.ErrHidden
		}
		if limit := time.Now().Add(2 * time.Minute); s.Expires.After(limit) {
			s.Expires = limit
		}
		id := p.Organization
		key, bearer := rand.Text(), rand.Text()+rand.Text()
		keys[i] = key
		credentials[bearer] = s
		c.tickets[key] = browserGrant{bearer: bearer, organization: fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), until: s.Expires}
	}
	iam, err := rbac.NewSyntheticHandler(db, credentials)
	if err != nil {
		return nil, nil, err
	}
	c.iam = iam
	return c, keys, nil
}

func (c *syntheticConsole) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || r.Host != c.host || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != "https://"+c.host {
		w.WriteHeader(403)
		return
	}
	if r.Method != "POST" || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		w.WriteHeader(404)
		return
	}
	if r.URL.Path == "/session" {
		c.login(w, r)
		return
	}
	g, status := c.authorize(r)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	if r.URL.Path == "/logout" {
		browserSet(w, "", -1)
		w.WriteHeader(204)
		return
	}
	c.routeSession(w, r, g)
}
func (c *syntheticConsole) routeSession(w http.ResponseWriter, r *http.Request, g browserGrant) {
	if c.ownerMode {
		c.owner(w, r, g)
		return
	}
	if g.campaigns != "" {
		c.draft(w, r, g)
		return
	}
	if g.placement != "" {
		c.placement(w, r, g)
		return
	}
	if r.URL.Path != "/organization" {
		w.WriteHeader(404)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", "/admin/v2/organizations/"+g.organization, nil)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	req.Header.Set("Authorization", "Bearer "+g.bearer)
	c.iam.ServeHTTP(w, req)
}

func browserSet(w http.ResponseWriter, value string, seconds int) {
	http.SetCookie(w, &http.Cookie{Name: browserCookie, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: seconds})
}

func (c *syntheticConsole) login(w http.ResponseWriter, r *http.Request) {
	ticket := r.Header.Get("X-Login-Ticket")
	c.mu.Lock()
	g, ok := c.tickets[ticket]
	if !ok || len(r.Header.Values("X-Login-Ticket")) != 1 || time.Until(g.until) < time.Second {
		c.mu.Unlock()
		w.WriteHeader(401)
		return
	}
	delete(c.tickets, ticket)
	key := rand.Text()
	g.csrf = rand.Text()
	c.sessions[key] = g
	c.mu.Unlock()
	browserSet(w, key, int(time.Until(g.until).Seconds()))
	if g.role != "" {
		w.Header().Set("X-Workspace", g.role)
		if g.campaigns != "" && g.role != "finance" {
			if c.publicationMode {
				w.Header().Set("X-Private-Publication", "paused")
			}
			w.Header().Set("X-Advertiser-ID", strings.TrimSuffix(strings.TrimPrefix(g.campaigns, "/admin/v2/advertisers/"), "/campaigns"))
		}
	}
	w.Header().Set("X-CSRF-Token", g.csrf)
	w.WriteHeader(204)
}

func (c *syntheticConsole) authorize(r *http.Request) (browserGrant, int) {
	cookies := r.CookiesNamed(browserCookie)
	if len(cookies) != 1 {
		return browserGrant{}, 401
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := cookies[0].Value
	g, ok := c.sessions[key]
	if !ok || !time.Now().Before(g.until) {
		delete(c.sessions, key)
		return browserGrant{}, 401
	}
	if len(r.Header.Values("X-CSRF-Token")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(g.csrf)) != 1 {
		return browserGrant{}, 403
	}
	if r.URL.Path == "/logout" {
		delete(c.sessions, key)
	}
	return g, 0
}
