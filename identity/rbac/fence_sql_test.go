package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

type fenceDriver struct {
	*voteDB
	epoch, release                  int64
	failQuery, failExec, failCommit bool
}

func (d *fenceDriver) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *fenceDriver) Begin() (driver.Tx, error)                    { return d, nil }
func (d *fenceDriver) Commit() error {
	if d.failCommit {
		return ErrUnavailable
	}
	return nil
}
func (d *fenceDriver) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	if d.failQuery {
		return nil, ErrUnavailable
	}
	values := []driver.Value{d.epoch}
	if strings.Contains(q, "LEFT JOIN") {
		values = append(values, d.release)
	}
	return &voteRows{values}, nil
}
func (d *fenceDriver) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if d.failExec {
		return nil, ErrUnavailable
	}
	if strings.HasPrefix(q, "INSERT") {
		d.release = d.epoch
	} else {
		d.epoch = args[0].Value.(int64)
	}
	return driver.RowsAffected(1), nil
}
func stubFence(t *testing.T) (*Fence, *fenceDriver, *fenceDriver) {
	t.Helper()
	open := func(d *fenceDriver) *sql.DB {
		db := sql.OpenDB(d)
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		})
		return db
	}
	a := &fenceDriver{voteDB: &voteDB{}, epoch: 2, release: 1}
	b := &fenceDriver{voteDB: &voteDB{}, epoch: 1}
	c := &fenceDriver{voteDB: &voteDB{}, epoch: 1}
	f, err := NewFence(open(a), open(b), open(c))
	if err != nil {
		t.Fatal(err)
	}
	return f, a, b
}

func TestWriteAdmission(t *testing.T) {
	f, a, b := stubFence(t)
	ctx, p := t.Context(), sessionForTest().Subject
	if _, err := NewFence(nil, nil, nil); err == nil {
		t.Fatal("nil stores")
	}
	if _, err := f.NewFencedHandler(nil); err != nil {
		t.Fatal(err)
	}
	check := func(target string, want error) {
		t.Helper()
		err := f.WithWrite(ctx, target, p, func(_ *sql.Tx, id ID) error {
			if id != p.Tenant {
				t.Fatal("wrong tenant")
			}
			return nil
		})
		if !errors.Is(err, want) {
			t.Fatalf("write %v want %v", err, want)
		}
	}
	check("supply", ErrUnavailable)
	check("other", ErrUnavailable)
	if err := f.Recover(ctx, p.Tenant); err != nil {
		t.Fatal(err)
	}
	check("supply", nil)
	check("demand", nil)
	a.failQuery = true
	check("supply", ErrUnavailable)
	a.failQuery = false
	a.release = 1
	check("supply", ErrUnavailable)
	a.release = 2
	if err := f.WithWrite(ctx, "supply", p, func(*sql.Tx, ID) error { return ErrHidden }); !errors.Is(err, ErrHidden) {
		t.Fatal(err)
	}
	b.failCommit = true
	check("supply", ErrCommitUnknown)
}

func TestFenceSQLFailures(t *testing.T) {
	f, a, b := stubFence(t)
	deny := func() {
		t.Helper()
		if f.Recover(t.Context(), ID{1}) == nil {
			t.Fatal("must not release")
		}
	}
	b.failExec = true
	deny()
	b.failExec = false
	b.failQuery = true
	deny()
	b.failQuery = false
	a.failExec = true
	deny()
	a.failExec = false
	if err := (sqlAuthority{f.identity}).release(t.Context(), ID{1}, 3); err == nil {
		t.Fatal("obsolete recovery")
	}
}
