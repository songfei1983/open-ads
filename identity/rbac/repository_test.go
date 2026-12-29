package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
)

type stubConnector struct {
	driver.Connector
	conn stubConn
}

func (c stubConnector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }

type stubConn struct {
	driver.Conn
	fail    bool
	missing bool
}

func (stubConn) Close() error { return nil }
func (c stubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.fail || query != lookupSQL || len(args) != 11 {
		return nil, errors.New("private database error")
	}
	return &stubRows{done: c.missing}, nil
}

type stubRows struct{ done bool }

func (*stubRows) Columns() []string { return []string{"name", "kind", "version"} }
func (*stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0], dest[1], dest[2] = "same", "publisher", int64(2)
	return nil
}

func TestRepository(t *testing.T) {
	p := Principal{Tenant: ID{1}, Actor: ID{2}, Membership: ID{3}, Organization: ID{4}, Kind: "publisher", Epoch: 2, ReadGrant: Binding{"tenant_admin", "tenant", ID{1}}}
	for _, tc := range []struct {
		conn stubConn
		want error
	}{
		{stubConn{}, nil}, {stubConn{missing: true}, ErrHidden}, {stubConn{fail: true}, ErrUnavailable},
	} {
		db := sql.OpenDB(stubConnector{conn: tc.conn})
		row, err := NewReader(fixture{p: p}, SQLRepository{DB: db}).Get(t.Context(), ID{4})
		if closeErr := db.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if !errors.Is(err, tc.want) || err == nil && (row.Name != "same" || row.Version != 2) {
			t.Fatal("repository result", err)
		}
	}
}

func (stubConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(1), nil
}
