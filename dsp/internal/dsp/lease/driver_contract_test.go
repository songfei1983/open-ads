package lease

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	contractItem  = "018f7a3b2c9d7e1fa3b4c5d6e7f89010"
	contractDaily = "018f7a3b2c9d7e1fa3b4c5d6e7f89011"
	contractTotal = "018f7a3b2c9d7e1fa3b4c5d6e7f89012"
)

var errStorage = errors.New("storage unavailable")
var contractDay = time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)

// Verify the driver's call order and bound values. No SQL evaluation or
// simulated balances: isolation and durable effects belong to integration.
type dbCall struct {
	match string
	rows  [][]driver.Value
	count int64
	err   error
	args  map[int]any
}

func call(match string, values ...driver.Value) dbCall {
	c := dbCall{match: match, count: 1}
	if len(values) > 0 {
		c.rows = [][]driver.Value{values}
	}
	return c
}
func (c dbCall) bind(i int, v any) dbCall {
	if c.args == nil {
		c.args = map[int]any{}
	}
	c.args[i] = v
	return c
}
func (c dbCall) fail(err error) dbCall { c.err = err; return c }
func (c dbCall) missed() dbCall        { c.count = 0; return c }

type contractDriver struct {
	t       *testing.T
	pending []dbCall
}

func contractStore(t *testing.T, calls ...dbCall) *SQLBudgetStore {
	t.Helper()
	d := &contractDriver{t, calls}
	db := sql.OpenDB(d)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if len(d.pending) > 0 {
			t.Errorf("missing %s", d.pending[0].match)
		}
	})
	s, err := NewSQLBudgetStore(db, "tenant")
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func (d *contractDriver) next(q string, args []driver.NamedValue) dbCall {
	d.t.Helper()
	q = strings.Join(strings.Fields(q), " ")
	if len(d.pending) == 0 || !strings.Contains(q, d.pending[0].match) {
		d.t.Fatalf("unexpected driver call %s, remaining %v", q, d.pending)
	}
	c := d.pending[0]
	d.pending = d.pending[1:]
	for i, want := range c.args {
		if i >= len(args) || !reflect.DeepEqual(args[i].Value, want) {
			d.t.Fatalf("%s param %d want %#v, args %v", c.match, i, want, args)
		}
	}
	return c
}
func (d *contractDriver) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *contractDriver) Driver() driver.Driver                        { return d }
func (d *contractDriver) Open(string) (driver.Conn, error)             { return d, nil }
func (d *contractDriver) Close() error                                 { return nil }
func (d *contractDriver) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (d *contractDriver) Begin() (driver.Tx, error) { return d, d.next("BEGIN", nil).err }
func (d *contractDriver) BeginTx(_ context.Context, o driver.TxOptions) (driver.Tx, error) {
	if o.Isolation != 0 && o.Isolation != driver.IsolationLevel(sql.LevelReadCommitted) {
		return nil, fmt.Errorf("unexpected isolation %v", o)
	}
	return d.Begin()
}
func (d *contractDriver) Commit() error   { return d.next("COMMIT", nil).err }
func (d *contractDriver) Rollback() error { return d.next("ROLLBACK", nil).err }
func (d *contractDriver) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c := d.next(q, args)
	return driver.RowsAffected(c.count), c.err
}
func (d *contractDriver) QueryContext(_ context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c := d.next(q, args)
	return &contractRows{rows: c.rows}, c.err
}

type contractRows struct{ rows [][]driver.Value }

func (r *contractRows) Columns() []string {
	if len(r.rows) == 0 {
		return []string{"empty"}
	}
	return make([]string, len(r.rows[0]))
}
func (r *contractRows) Close() error { return nil }
func (r *contractRows) Next(dst []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dst, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

// Each failing statement must terminate the transaction, including writes
// after a successful first scope. Commit errors have an uncertain outcome.
func verifyFailures(t *testing.T, plan []dbCall, run func(*SQLBudgetStore) error, afterCommitFailure ...dbCall) {
	t.Helper()
	for i, c := range plan {
		t.Run(fmt.Sprintf("%02d_%s", i, c.match), func(t *testing.T) {
			steps := append([]dbCall{}, plan[:i]...)
			steps = append(steps, c.fail(errStorage))
			if i > 0 && plan[0].match == "BEGIN" && c.match != "COMMIT" {
				steps = append(steps, call("ROLLBACK"))
			}
			if c.match == "COMMIT" {
				steps = append(steps, afterCommitFailure...)
			}
			if err := run(contractStore(t, steps...)); !errors.Is(err, errStorage) {
				t.Fatalf("lost driver error: %v", err)
			}
		})
	}
}
