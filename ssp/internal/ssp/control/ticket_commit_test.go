//go:build qualitylive && inventorylive

package control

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

// Only a dedicated disposable supply connection uses this fault. No traffic
// is recorded. The uncompressed test driver writes one COM_QUERY for COMMIT.
type lostCommit struct {
	net.Conn
	after    bool
	fired    *atomic.Bool
	awaiting atomic.Bool
}

func (c *lostCommit) Write(b []byte) (int, error) {
	if len(b) == 11 && b[3] == 0 && b[4] == 3 && string(b[5:]) == "COMMIT" && !c.fired.Load() {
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
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr, cfg.DBName = "tcp", os.Getenv("RBAC_SUPPLY_ADDR"), "ssp_db"
	cfg.User, cfg.Passwd = "probe", os.Getenv("RBAC_LIVE_PASSWORD")
	if !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.Passwd == "" {
		t.Fatal("isolated supply required")
	}
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &lostCommit{Conn: conn, after: after, fired: fired}, nil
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

func TestTicketCommit(t *testing.T) {
	for i, name := range []string{"before_send", "server_ok_lost"} {
		t.Run(name, func(t *testing.T) {
			p := seedReview(t, byte(73+i))
			before := p.bookTicket(t)
			var fired atomic.Bool
			probe := *p.inventoryProbe
			probe.supply = commitDB(t, i == 1, &fired)
			broken := &reviewProbe{inventoryProbe: &probe, id: p.id, cmd: p.cmd}
			broken.access = broken.reviewer(t, 30, 30, 1)
			serveTickets(t, broken).post(t, parentID, "/actions", parentID, decisionBody, 503, 0)
			if !fired.Load() {
				t.Fatal("commit boundary not reached")
			}
			p.checkRows(t, i)
			clean := serveTickets(t, p)
			if i == 0 {
				clean.post(t, parentID, "/receipt", parentID, decisionBody, 404, 0)
			} else {
				clean.post(t, parentID, "/receipt", parentID, decisionBody, 200, 2)
				clean.post(t, parentID, "/actions", parentID, decisionBody, 200, 2)
			}
			p.checkRows(t, i)
			if p.money(t) != before {
				t.Fatal("ledger changed")
			}
		})
	}
}
