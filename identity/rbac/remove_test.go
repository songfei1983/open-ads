package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"github.com/google/uuid"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func removeHTTP(ctx context.Context, h http.Handler, key, path, version string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, "DELETE", "/admin/v2/"+path, nil)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Actor", "forged")
	req.Header.Set("X-Tenant-ID", uuid.NewString())
	req.Header.Set("If-Match", version)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

type removeDB struct {
	*voteDB
	blocked bool
}

func (d *removeDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *removeDB) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.HasPrefix(q, "SELECT EXISTS") {
		return &voteRows{[]driver.Value{d.blocked}}, nil
	}
	return d.voteDB.QueryContext(ctx, q, args)
}
func TestRemove(t *testing.T) {
	for _, tc := range []struct {
		resource, fail string
		blocked        bool
		status         int
	}{
		{"memberships", "", true, 409}, {"organizations", "", true, 409},
		{"memberships", "", false, 204}, {"organizations", "", false, 204},
		{"memberships", "UPDATE membership", false, 503}, {"organizations", "UPDATE tenant", false, 503},
		{"memberships", "INSERT INTO audit", false, 503}, {"organizations", "SELECT version", false, 503},
	} {
		d := &removeDB{&voteDB{fail: tc.fail}, tc.blocked}
		db := sql.OpenDB(d)
		s := sessionForTest()
		s.Grants = []Binding{{"tenant_admin", "tenant", s.Subject.Tenant}}
		key := uuid.NewString()
		h, err := NewSyntheticHandler(db, map[string]Session{key: s})
		if err != nil {
			t.Fatal(err)
		}
		w := removeHTTP(t.Context(), h, key, tc.resource+"/"+uuid.NewString(), `"1"`)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || d.committed != (tc.status == 204) {
			t.Fatalf("%s got %d want %d", tc.resource, w.Code, tc.status)
		}
	}
}
