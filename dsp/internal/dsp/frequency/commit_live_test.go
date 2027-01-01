//go:build frequencylive

package frequency

import (
	"context"
	"database/sql"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestFrequencyCommit(t *testing.T) {
	for i, name := range []string{"before_send", "server_ok_lost"} {
		t.Run(name, func(t *testing.T) {
			db := liveDB(t)
			r := seed(t, db, byte(71+i))
			want, n := "unknown", 0
			if i == 1 {
				r = opportunity(r, 12)
				want, n = "held", 1
			}
			var fired atomic.Bool
			fault := commitDB(t, i == 1, &fired)
			id, err := reserve(t.Context(), fault, r, r.Earliest)
			if !fired.Load() || err == nil || id != ([32]byte{}) {
				t.Fatalf("fault=%t error=%v nonzero=%t", fired.Load(), err, id != ([32]byte{}))
			}
			waitForGuard(t, db, r)
			inspectChild(t, r, want)
			inspectChild(t, r, want)
			countRows(t, db, r, n, 6*n)
			t.Logf("fault fired, no receipt; holds=%d allocations=%d", n, 6*n)
		})
	}
}

// The fault transaction locked this row before inserting. Wait for MariaDB
// to finish commit or disconnect rollback before checking visibility.
func waitForGuard(t *testing.T, db *sql.DB, r Request) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var gen uint64
	err = tx.QueryRowContext(t.Context(), "SELECT gen FROM fc_guard WHERE tenant=? AND subject_ref=? FOR UPDATE", r.Tenant[:], r.Subject[:]).Scan(&gen)
	if e := tx.Rollback(); e != nil {
		t.Fatal(e)
	}
	if err != nil || gen != r.Generation {
		t.Fatal("guard barrier", err)
	}
}

// Adapted from the SSP ticket fault for the isolated, uncompressed test connection.
type lostCommit struct {
	net.Conn
	after    bool
	fired    *atomic.Bool
	awaiting atomic.Bool
	skip     *atomic.Int32
}

func (c *lostCommit) Write(b []byte) (int, error) {
	if len(b) == 11 && b[3] == 0 && b[4] == 3 && string(b[5:]) == "COMMIT" && !c.fired.Load() {
		if c.skip.Add(-1) >= 0 {
			return c.Conn.Write(b)
		}
		if !c.after {
			c.fired.Store(true)
			if err := c.Close(); err != nil {
				return 0, err
			}
			return 0, net.ErrClosed
		}
		c.awaiting.Store(true)
	}
	return c.Conn.Write(b)
}

func (c *lostCommit) Read(b []byte) (int, error) {
	if c.awaiting.Swap(false) {
		// Consume the actual server OK header and status byte before disconnecting.
		var header [5]byte
		if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
			return 0, err
		}
		if header[3] == 1 && header[4] == 0 {
			c.fired.Store(true)
		}
		if err := c.Close(); err != nil {
			return 0, err
		}
		return 0, io.ErrUnexpectedEOF
	}
	return c.Conn.Read(b)
}

func commitDB(t *testing.T, after bool, fired *atomic.Bool) *sql.DB {
	t.Helper()
	return commitAfterDB(t, after, fired, 0)
}
func commitAfterDB(t *testing.T, after bool, fired *atomic.Bool, skip int32) *sql.DB {
	t.Helper()
	var left atomic.Int32
	left.Store(skip)
	cfg, err := mysql.ParseDSN(os.Getenv("FREQUENCY_DSN"))
	if err != nil || cfg.Net != "tcp" || cfg.DBName != "frequency_live" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.Passwd == "" {
		t.Fatal("isolated frequency database required")
	}
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &lostCommit{Conn: conn, after: after, fired: fired, skip: &left}, nil
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}
