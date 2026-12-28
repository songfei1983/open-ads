package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

// Synthetic owner access is restricted to a dedicated IAM fence and TLS origin.
func newOwnerConsole(host string, fence *rbac.Fence, users []rbac.Session) (http.Handler, []string, error) {
	if host == "" || fence == nil || len(users) == 0 || len(users) > 32 {
		return nil, nil, rbac.ErrUnavailable
	}
	c := &syntheticConsole{host: host, ownerMode: true, tickets: map[string]browserGrant{}, sessions: map[string]browserGrant{}}
	tickets := make([]string, len(users))
	credentials := map[string]rbac.Session{}
	for i, s := range users {
		p := s.Subject
		if p.Service || !time.Now().Before(s.Expires) || len(s.Grants) != 1 || !rbac.Eligible(p, s.Grants[0], "tenant", p.Tenant, "organization.manage") {
			return nil, nil, rbac.ErrHidden
		}
		if limit := time.Now().Add(2 * time.Minute); s.Expires.After(limit) {
			s.Expires = limit
		}
		ticket, bearer := rand.Text(), rand.Text()+rand.Text()
		credentials[bearer] = s
		tickets[i] = ticket
		c.tickets[ticket] = browserGrant{role: "tenant_admin", bearer: bearer, until: s.Expires}
	}
	iam, err := fence.NewFencedHandler(credentials)
	if err != nil {
		return nil, nil, err
	}
	c.iam = iam
	return http.HandlerFunc(c.workspacePage), tickets, nil
}

var ownerObject = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")

func ownerTarget(r *http.Request) (string, string) {
	resource, op, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/owner/"), "/")
	if !ok || !strings.HasPrefix(r.URL.Path, "/owner/") {
		return "", ""
	}
	path := "/admin/v2/" + resource
	if resource == "role-bindings" && op == "revoke" && ownerObject.MatchString(r.Header.Get("X-Object-ID")) {
		return "DELETE", path + "/" + r.Header.Get("X-Object-ID")
	}
	if resource != "organizations" && resource != "memberships" {
		return "", ""
	}
	switch op {
	case "create":
		return "POST", path
	case "detail":
		if id := r.Header.Get("X-Object-ID"); ownerObject.MatchString(id) {
			return "GET", path + "/" + id
		}
	case "list":
		q := url.Values{}
		for _, key := range []string{"limit", "cursor"} {
			if value := r.Header.Get("X-" + key); value != "" {
				q.Set(key, value)
			}
		}
		return "GET", path + "?" + q.Encode()
	}
	return "", ""
}

func (c *syntheticConsole) owner(w http.ResponseWriter, r *http.Request, g browserGrant) {
	for _, key := range []string{"X-Actor", "X-Actor-ID", "X-Tenant", "X-Tenant-ID", "Authorization"} {
		if len(r.Header.Values(key)) != 0 {
			w.WriteHeader(403)
			return
		}
	}
	for _, key := range []string{"Idempotency-Key", "If-Match", "X-Object-ID", "X-Limit", "X-Cursor"} {
		if len(r.Header.Values(key)) > 1 {
			w.WriteHeader(400)
			return
		}
	}
	method, target := ownerTarget(r)
	if method == "" {
		w.WriteHeader(404)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		w.WriteHeader(503)
		return
	}
	req.Header.Set("Authorization", "Bearer "+g.bearer)
	switch method {
	case "POST":
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", r.Header.Get("Idempotency-Key"))
		req.Body = r.Body
	case "DELETE":
		req.Header.Set("If-Match", r.Header.Get("If-Match"))
	}
	c.iam.ServeHTTP(w, req)
}
