package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type catalogDB struct{ *voteDB }

func (d *catalogDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *catalogDB) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.HasPrefix(q, "SELECT id,") {
		return d.voteDB.QueryContext(ctx, q, args)
	}
	id := ID{1}
	vals := []driver.Value{id[:], int64(3), false, "A", "agency", nil}
	if strings.Contains(q, " FROM membership ") {
		vals = []driver.Value{id[:], int64(3), false, id[:], id[:]}
	}
	if strings.Contains(q, " FROM role_binding ") {
		vals = []driver.Value{id[:], int64(3), false, id[:], "tenant_admin", "tenant", id[:]}
	}
	return &voteRows{vals}, nil
}

func TestCatalog(t *testing.T) {
	db := sql.OpenDB(&catalogDB{&voteDB{}})
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s := sessionForTest()
	admin, other := uuid.NewString(), uuid.NewString()
	users := map[string]Session{other: s}
	s.Grants = []Binding{{"tenant_admin", "tenant", s.Subject.Tenant}}
	users[admin] = s
	h, err := NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	id := "/" + uuid.UUID(ID{1}).String()
	for _, c := range []struct {
		path, token string
		status      int
	}{
		{"organizations?limit=1", admin, 200}, {"memberships", admin, 200}, {"role-bindings", admin, 200},
		{"memberships" + id, admin, 200}, {"role-bindings" + id, admin, 200},
		{"memberships", other, 403}, {"role-bindings" + id, other, 404},
		{"memberships?limit=101", admin, 400}, {"memberships?limit=0", admin, 400},
		{"memberships?cursor=bad", admin, 400}, {"memberships?tenant=1", admin, 400},
		{"memberships?limit=1&limit=2", admin, 400}, {"memberships" + id + "?limit=1", admin, 400},
		{"memberships/invalid", admin, 404},
	} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/admin/v2/"+c.path, nil)
		req.Header.Set("Authorization", "Bearer "+c.token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != c.status || strings.Contains(w.Body.String(), admin) {
			t.Fatalf("%s got %d", c.path, w.Code)
		}
	}
}

func TestCursorScope(t *testing.T) {
	h := synthetic{}
	p := sessionForTest().Subject
	q := page{resource: "memberships"}
	cursor := h.cursor(p, q.resource, ID{8})
	result, code := h.pageParams(q, p, "cursor="+cursor)
	if code != 0 || result.after != (ID{8}) {
		t.Fatal("cursor round trip")
	}
	for _, mutate := range []func(*Principal){
		func(p *Principal) { p.Epoch++ }, func(p *Principal) { p.Actor = ID{9} },
		func(p *Principal) { p.Tenant = ID{9} }, func(p *Principal) { p.Membership = ID{9} },
	} {
		other := p
		mutate(&other)
		if _, status := h.pageParams(q, other, "cursor="+cursor); status != 400 {
			t.Fatal("cursor crossed scope")
		}
	}
}
