package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type createDB struct{ *voteDB }

func (d *createDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *createDB) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(q, "creation_receipt") {
		return &emptyReceipt{}, nil
	}
	return d.voteDB.QueryContext(ctx, q, args)
}

func postResource(t *testing.T, h http.Handler, key, resource, request, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/admin/v2/"+resource, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Idempotency-Key", request)
	req.Header.Set("X-Actor", "untrusted")
	req.Header.Set("X-Tenant-ID", uuid.NewString())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status || strings.Contains(w.Body.String(), key) {
		t.Fatalf("create %s got %d want %d", resource, w.Code, status)
	}
	return w
}

func TestCreate(t *testing.T) {
	d := &createDB{&voteDB{}}
	db := sql.OpenDB(d)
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
	const org = `{"name":"agency","kind":"agency"}`
	for _, body := range []string{`{}`, `{"name":"A","kind":"unknown"}`, `{"name":"x","kind":"agency","actor":"fake"}`, org + org, `{"name":"a","name":"b","kind":"agency"}`, `{"name":"x","kind":"agency","parent_id":"bad"}`} {
		postResource(t, h, admin, "organizations", uuid.NewString(), body, 400)
	}
	postResource(t, h, other, "organizations", uuid.NewString(), org, 403)
	postResource(t, h, admin, "organizations", "", org, 400)
	postResource(t, h, admin, "organizations", uuid.NewString(), org, 201)
	postResource(t, h, admin, "memberships", uuid.NewString(), org, 400)
	d.fail = "INSERT INTO audit_event"
	postResource(t, h, admin, "organizations", uuid.NewString(), org, 503)
}

type emptyReceipt struct{ voteRows }

func (*emptyReceipt) Columns() []string { return []string{"digest", "id"} }

func TestCreateReferences(t *testing.T) {
	d := &createDB{&voteDB{}}
	db := sql.OpenDB(d)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s := sessionForTest()
	s.Grants = []Binding{{"tenant_admin", "tenant", s.Subject.Tenant}}
	key := uuid.NewString()
	h, err := NewSyntheticHandler(db, map[string]Session{key: s})
	if err != nil {
		t.Fatal(err)
	}
	org := `{"name":"A","kind":"agency","parent_id":"` + uuid.NewString() + `"}`
	member := `{"principal_id":"` + uuid.NewString() + `","organization_id":"` + uuid.NewString() + `"}`
	postResource(t, h, key, "organizations", uuid.NewString(), org, 201)
	postResource(t, h, key, "memberships", uuid.NewString(), member, 201)
	for _, fail := range []string{"SELECT epoch", "SELECT 1", "creation_receipt", "INSERT INTO membership"} {
		d.fail = fail
		postResource(t, h, key, "memberships", uuid.NewString(), member, 503)
	}
}
