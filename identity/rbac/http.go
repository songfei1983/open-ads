package rbac

import (
	"context"
	"crypto/rand"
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
	cursorKey [32]byte
	fence     *Fence
	repo      SQLRepository
	sessions  map[[32]byte]Session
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
	h := synthetic{repo: SQLRepository{DB: db}, fence: f}
	rand.Read(h.cursorKey[:])
	sessions, err := copySessions(credentials)
	if err != nil {
		return nil, err
	}
	h.sessions = sessions
	mux := http.NewServeMux()
	for _, resource := range []string{"organizations", "memberships", "role-bindings"} {
		mux.HandleFunc("GET /admin/v2/"+resource, h.route(resource))
		mux.HandleFunc("GET /admin/v2/"+resource+"/{id}", h.route(resource))
	}
	for _, resource := range []string{"organizations", "memberships", "role-bindings"} {
		mux.HandleFunc("POST /admin/v2/"+resource, h.route(resource))
	}
	for _, resource := range []string{"organizations", "memberships", "role-bindings"} {
		mux.HandleFunc("DELETE /admin/v2/"+resource+"/{id}", h.route(resource))
	}
	return mux, nil
}

func (h synthetic) route(resource string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		session, found := h.sessions[sha256.Sum256([]byte(token))]
		if !ok || len(r.Header.Values("Authorization")) != 1 || !found || !time.Now().Before(session.Expires) {
			writeFailure(w, 401, "unauthenticated")
			return
		}
		audit := &denialWriter{ResponseWriter: w, db: h.repo.DB, actor: session.Subject, method: r.Method, resource: resource}
		defer audit.record(r.Context())
		w = audit
		if r.Method == http.MethodPost {
			h.create(w, r, session, resource)
			return
		}
		if r.Method != http.MethodDelete && (resource != "organizations" || r.PathValue("id") == "") {
			h.catalog(w, r, session, resource)
			return
		}
		h.detail(w, r, session, resource)
	}
}
func (h synthetic) detail(w http.ResponseWriter, r *http.Request, session Session, resource string) {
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
		h.vote(w, r, session, ID(id), resource)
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
	request := uuid.New()
	if audit, ok := w.(*denialWriter); ok && (status == 403 || status == 404 || status == 409) {
		audit.request = request
	}
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]string{"code": code, "request_id": request.String()}); err != nil {
		return
	}
}

func copySessions(credentials map[string]Session) (map[[32]byte]Session, error) {
	sessions := make(map[[32]byte]Session, len(credentials))
	for token, s := range credentials {
		if len(token) < 32 || strings.ContainsAny(token, " \t\r\n") || !s.Subject.valid() {
			return nil, ErrUnauthenticated
		}
		s.Grants = slices.Clone(s.Grants)
		sessions[sha256.Sum256([]byte(token))] = s
	}
	return sessions, nil
}
