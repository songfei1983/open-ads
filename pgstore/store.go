// Package pgstore adapts the current SSP and DSP query templates for the
// isolated PostgreSQL evaluation. It is not a general MySQL SQL parser.
package pgstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// IsPostgres allows the hot path to use native PostgreSQL statements.
func IsPostgres(db *sql.DB) bool {
	_, ok := db.Driver().(*stdlib.Driver)
	return ok
}

func Open(host string, port int, database, user, password string) (*sql.DB, error) {
	if host != "postgres" || port != 5432 || (database != "ssp_db" && database != "dsp_db") {
		return nil, errors.New("PostgreSQL experiment requires isolated sandbox endpoint")
	}
	c, err := newConnector(host, port, database, user, password)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(c), nil
}

// TestConnector targets only a disposable loopback fixture.
func TestConnector(service, port, password string) (driver.Connector, error) {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1024 || n > 65535 || (service != "ssp" && service != "dsp") || password == "" {
		return nil, errors.New("invalid PostgreSQL test endpoint")
	}
	return newConnector("127.0.0.1", n, service+"_db", service+"_user", password)
}

func newConnector(host string, port int, database, user, password string) (driver.Connector, error) {
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/" + database, User: url.UserPassword(user, password), RawQuery: "sslmode=disable&timezone=UTC"}
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, errors.New("invalid experiment database configuration")
	}
	return connector{stdlib.GetConnector(*cfg)}, nil
}

type connector struct{ driver.Connector }
type connection struct{ *stdlib.Conn }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	raw, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &connection{raw.(*stdlib.Conn)}, nil
}

func (c *connection) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	stmt, err := translate(q)
	if err != nil {
		return nil, err
	}
	return c.Conn.ExecContext(ctx, stmt, args)
}
func (c *connection) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	stmt, err := translate(q)
	if err != nil {
		return nil, err
	}
	return c.Conn.QueryContext(ctx, stmt, args)
}
func (c *connection) Prepare(q string) (driver.Stmt, error) {
	return c.PrepareContext(context.Background(), q)
}
func (c *connection) PrepareContext(ctx context.Context, q string) (driver.Stmt, error) {
	stmt, err := translate(q)
	if err != nil {
		return nil, err
	}
	return c.Conn.PrepareContext(ctx, stmt)
}

func State(err error) string {
	var e interface{ SQLState() string }
	if errors.As(err, &e) {
		return e.SQLState()
	}
	return ""
}

var templates sync.Map
var value = regexp.MustCompile(`VALUES\(([a-z_][a-z_0-9]*)\)`)
var targets = map[string]string{
	"tenant":                          "tenant_id",
	"dsp_config_manifest_clock":       "tenant_id",
	"dsp_endpoint_creative_whitelist": "tenant_id,dsp_endpoint_id,creative_id",
	"dsp_creative_asset_registry":     "tenant_id,asset_ref",
	"ssp_published_config":            "tenant_id,aggregate_type,aggregate_id",
	"dsp_published_config":            "tenant_id,aggregate_type,aggregate_id",
	"budget_account":                  "tenant_id,line_item_id,budget_scope,period_start",
	"budget_lease":                    "tenant_id,lease_id",
	"dsp_notice_quarantine":           "tenant_id,source_event_key",
	"dsp_delivery_event":              "tenant_id,source_event_key",
	"publisher_payable_ledger":        "tenant_id,idempotency_key",
	"advertiser_spend_ledger":         "tenant_id,idempotency_key",
	"ssp_billable_outbox":             "tenant_id,source_event_key",
}
var dialect = strings.NewReplacer(
	"UNHEX(?)", "decode(?,'hex')",
	"DATE_ADD(UTC_TIMESTAMP(6), INTERVAL LEAST(300, POW(2, LEAST(failed_attempts + 1, 8))) SECOND)", "statement_timestamp() + LEAST(300, POWER(2, LEAST(failed_attempts+1,8))) * interval '1 second'",
	"UTC_TIMESTAMP(6)", "statement_timestamp()", "NOW(6)", "statement_timestamp()",
	"HEX(o.event_id)", "upper(encode(o.event_id,'hex'))",
	"IF(o.published_at IS NULL, 'pending', 'published')", "CASE WHEN o.published_at IS NULL THEN 'pending' ELSE 'published' END",
	"IF(runtime_managed,0,held_micros)", "CASE WHEN runtime_managed THEN 0 ELSE held_micros END",
	"IF(runtime_managed AND held_micros > 0, 'active', 'settled')", "CASE WHEN runtime_managed AND held_micros > $1 THEN 'active' ELSE 'settled' END",
)

func translate(q string) (string, error) {
	if v, ok := templates.Load(q); ok {
		return v.(string), nil
	}
	s := dialect.Replace(strings.TrimSpace(q))
	if left, right, ok := strings.Cut(s, "ON DUPLICATE KEY UPDATE"); ok {
		fields := strings.Fields(left)
		if len(fields) < 3 || fields[0] != "INSERT" || fields[1] != "INTO" {
			return "", errors.New("unexpected upsert")
		}
		table := fields[2]
		key, ok := targets[table]
		if !ok {
			return "", fmt.Errorf("unknown PostgreSQL conflict target %q", table)
		}
		right = strings.TrimSpace(right)
		right = value.ReplaceAllString(right, "EXCLUDED.$1")
		right = strings.ReplaceAll(right, "manifest_version = manifest_version + 1", "manifest_version = dsp_config_manifest_clock.manifest_version + 1")
		right = strings.ReplaceAll(right, "GREATEST(version,", "GREATEST("+table+".version,")
		s = left + "ON CONFLICT (" + key + ") DO UPDATE SET " + right
		if right == "entry_id = entry_id" || right == "event_id = event_id" {
			s = left + "ON CONFLICT (" + key + ") DO NOTHING"
		}
	}
	var b strings.Builder
	n := 0
	quoted := false
	for _, r := range s {
		if r == '\'' {
			quoted = !quoted
		}
		if r == '?' && !quoted {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		} else {
			b.WriteRune(r)
		}
	}
	if quoted {
		return "", errors.New("unclosed SQL literal")
	}
	stmt := b.String()
	templates.Store(q, stmt)
	return stmt, nil
}
