package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

type voteDB struct {
	driver.Connector
	driver.Conn
	fail                  string
	proposer              ID
	committed, rolledBack bool
}

func (v *voteDB) Connect(context.Context) (driver.Conn, error) { return v, nil }
func (v *voteDB) Close() error                                 { return nil }
func (v *voteDB) Begin() (driver.Tx, error)                    { return v, nil }
func (v *voteDB) Commit() error                                { v.committed = true; return nil }
func (v *voteDB) Rollback() error                              { v.rolledBack = true; return nil }
func (v *voteDB) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	if v.fail != "" && strings.Contains(q, v.fail) {
		return nil, errors.New("write failure")
	}
	return driver.RowsAffected(1), nil
}

type voteRows struct{ values []driver.Value }

func (v *voteRows) Columns() []string { return make([]string, len(v.values)) }
func (v *voteRows) Close() error      { return nil }
func (v *voteRows) Next(dest []driver.Value) error {
	if len(v.values) == 0 {
		return io.EOF
	}
	copy(dest, v.values)
	v.values = nil
	return nil
}
func (v *voteDB) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	if v.fail != "" && strings.Contains(q, v.fail) {
		return nil, errors.New("read failure")
	}
	switch {
	case strings.Contains(q, "SELECT epoch"):
		return &voteRows{[]driver.Value{int64(2)}}, nil
	case strings.Contains(q, "SELECT actor_id"):
		if v.proposer == (ID{}) {
			return &voteRows{}, nil
		}
		return &voteRows{[]driver.Value{v.proposer[:], v.proposer[:]}}, nil
	default:
		return &voteRows{[]driver.Value{int64(1)}}, nil
	}
}

func TestVoteBoundaries(t *testing.T) {
	for _, tc := range []struct {
		match   string
		actor   ID
		failure string
		status  int
	}{
		{"", ID{}, "", 428}, {"W/\"1\"", ID{}, "", 400}, {"\"2\"", ID{}, "", 412},
		{"\"1\"", ID{}, "", 202}, {"\"1\"", ID{2}, "", 409}, {"\"1\"", ID{9}, "", 204},
		{"\"1\"", ID{9}, "SELECT epoch", 503}, {"\"1\"", ID{9}, "SELECT version", 503},
		{"\"1\"", ID{9}, "SELECT actor_id", 503}, {"\"1\"", ID{9}, "SELECT 1", 503},
		{"\"1\"", ID{}, "INSERT INTO pending", 503}, {"\"1\"", ID{9}, "UPDATE tenant", 503},
		{"\"1\"", ID{9}, "INSERT INTO audit", 503},
	} {
		conn := &voteDB{fail: tc.failure, proposer: tc.actor}
		db := sql.OpenDB(conn)
		s := sessionForTest()
		s.Grants = append(s.Grants, Binding{"tenant_admin", "tenant", s.Subject.Tenant})
		key := uuid.NewString()
		h, err := NewSyntheticHandler(db, map[string]Session{key: s})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(t.Context(), "DELETE", "/admin/v2/role-bindings/"+uuid.NewString(), nil)
		r.Header.Set("Authorization", "Bearer "+key)
		r.Header.Set("If-Match", tc.match)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if w.Code != tc.status || conn.committed != (tc.status < 300) || tc.status == 503 && !conn.rolledBack {
			t.Fatalf("vote %d expected %d", w.Code, tc.status)
		}
	}
}
