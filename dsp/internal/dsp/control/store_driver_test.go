package control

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
	ctlTenant   = "018f7a3b2c9d7e1fa3b4c5d6e7f89013"
	ctlItem     = "018f7a3b2c9d7e1fa3b4c5d6e7f89010"
	ctlCampaign = "018f7a3b2c9d7e1fa3b4c5d6e7f89011"
	ctlCreative = "018f7a3b2c9d7e1fa3b4c5d6e7f89012"
)

var errStorage = errors.New("storage unavailable")
var contractDay = time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)

// Verify the driver's call order and bound values. No SQL evaluation or
// simulated persistence: isolation and durable effects belong to integration.
type dbCall struct {
	match   string
	rows    [][]driver.Value
	count   int64
	err     error
	capture func([]driver.NamedValue)
	args    map[int]any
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

type contractDriver struct {
	t       *testing.T
	pending []dbCall
}

func contractStore(t *testing.T, calls ...dbCall) *SQLStore {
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
	s, err := NewSQLStore(db, ctlTenant)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func (d *contractDriver) next(q string, args []driver.NamedValue) dbCall {
	d.t.Helper()
	q = strings.Join(strings.Fields(q), " ")
	if len(d.pending) == 0 || !strings.Contains(q, d.pending[0].match) {
		d.t.Fatalf("unexpected driver call %s, remaining calls %d", q, len(d.pending))
	}
	c := d.pending[0]
	d.pending = d.pending[1:]
	if c.capture != nil {
		c.capture(args)
	}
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
// after a successful projection write. Commit errors have an uncertain outcome.
func verifyFailures(t *testing.T, plan []dbCall, run func(*SQLStore) error) {
	t.Helper()
	inTx := false
	for i, c := range plan {
		t.Run(fmt.Sprintf("%02d_%s", i, c.match), func(t *testing.T) {
			steps := append([]dbCall{}, plan[:i]...)
			steps = append(steps, c.fail(errStorage))
			if inTx && c.match != "COMMIT" {
				steps = append(steps, call("ROLLBACK"))
			}
			if err := run(contractStore(t, steps...)); !errors.Is(err, errStorage) {
				t.Fatalf("lost driver error: %v", err)
			}
		})
		if c.match == "BEGIN" {
			inTx = true
		}
	}
}

func raw(id string) []byte {
	b, err := uuidBytes(id)
	if err != nil {
		panic(err)
	}
	return b
}
func tenantCall(q string, values ...driver.Value) dbCall {
	return call(q, values...).bind(0, raw(ctlTenant))
}
func resourceCall(q, id string, values ...driver.Value) dbCall {
	return tenantCall(q, values...).bind(1, raw(id))
}
