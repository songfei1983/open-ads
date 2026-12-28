package rbac

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Session pins one trusted membership. Grants are an upper bound, never
// sufficient without the same scope and role in the live database.
type Session struct {
	Subject Principal
	Grants  []Binding
	Expires time.Time
}

type resolved Principal

func (p resolved) Resolve(context.Context) (Principal, error) { return Principal(p), nil }

type synthetic struct {
	fence    *Fence
	repo     SQLRepository
	sessions map[[32]byte]Session
}

// NewSyntheticHandler is opt-in and deliberately not mounted by any binary.
// Provision a distinct random opaque bearer per synthetic membership.
func NewSyntheticHandler(db *sql.DB, credentials map[string]Session) (http.Handler, error) {
	return newHandler(db, credentials, nil)
}

// NewFencedHandler reports successful revocation only after both targets drain.
func (f *Fence) NewFencedHandler(credentials map[string]Session) (http.Handler, error) {
	return newHandler(f.identity, credentials, f)
}

func newHandler(db *sql.DB, credentials map[string]Session, f *Fence) (http.Handler, error) {
	h := synthetic{repo: SQLRepository{DB: db}, sessions: make(map[[32]byte]Session), fence: f}
	for token, s := range credentials {
		if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") || !s.Subject.valid() {
			return nil, ErrUnauthenticated
		}
		s.Grants = slices.Clone(s.Grants)
		h.sessions[sha256.Sum256([]byte(token))] = s
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/v2/organizations/{id}", h.get)
	mux.HandleFunc("DELETE /admin/v2/role-bindings/{id}", h.get)
	return mux, nil
}

func (h synthetic) get(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	session, found := h.sessions[sha256.Sum256([]byte(token))]
	if !ok || len(r.Header.Values("Authorization")) != 1 || !found || !time.Now().Before(session.Expires) {
		writeFailure(w, 401, "unauthenticated")
		return
	}
	if r.URL.RawQuery != "" {
		writeFailure(w, 400, "bad_request")
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id.String() != r.PathValue("id") {
		writeFailure(w, 404, "not_found")
		return
	}
	if r.Method == http.MethodDelete {
		h.vote(w, r, session, ID(id))
		return
	}
	row, err := h.read(r.Context(), session, ID(id))
	if errors.Is(err, ErrHidden) {
		writeFailure(w, 404, "not_found")
		return
	}
	if err != nil {
		writeFailure(w, 503, "unavailable")
		return
	}
	w.Header().Set("ETag", strconv.Quote(strconv.FormatUint(row.Version, 10)))
	if err := json.NewEncoder(w).Encode(map[string]any{"id": id, "name": row.Name, "kind": row.Kind, "version": row.Version, "state": "active"}); err != nil {
		return
	}
}

func (h synthetic) read(ctx context.Context, s Session, id ID) (Organization, error) {
	p := s.Subject
	for _, g := range s.Grants {
		if g.Scope == "tenant" && g.Target != p.Tenant || g.Scope == "organization" && g.Target != id {
			continue
		}
		p.ReadGrant = g
		row, err := NewReader(resolved(p), h.repo).Get(ctx, id)
		if !errors.Is(err, ErrHidden) {
			return row, err
		}
	}
	return Organization{}, ErrHidden
}

func writeFailure(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"code": code, "request_id": uuid.NewString()}); err != nil {
		return
	}
}
