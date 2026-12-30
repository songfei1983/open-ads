//go:build projectionlive

// Package projection drains isolated, source-local measurement queues.
package projection

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

var ErrQuarantined = errors.New("projection blocked by quarantined event")
var errUnconfirmed = errors.New("analytics write not confirmed")

type Projector struct {
	db                 *sql.DB
	tenant             []byte
	tenantID, source   string
	client             *http.Client
	endpoint, password string
}

// New binds a worker to one synthetic database, tenant and source.
func New(db *sql.DB, tenantID, source, addr, password string) (*Projector, error) {
	tenant, err := hex.DecodeString(tenantID)
	if err != nil || len(tenant) != 16 || db == nil || (source != "ssp" && source != "dsp") {
		return nil, errUnconfirmed
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || password == "" {
		return nil, errUnconfirmed
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Projector{db, tenant, hex.EncodeToString(tenant), source, client, "http://" + addr + "/?wait_end_of_query=1", password}, nil
}

type projectionRow struct {
	seq          uint64
	id, state    string
	data, digest []byte
}

func (r projectionRow) valid(ctx context.Context, tx *sql.Tx, p *Projector) error {
	sum := sha256.Sum256(r.data)
	var f map[string]json.RawMessage
	if !bytes.Equal(r.digest, sum[:]) || json.Unmarshal(r.data, &f) != nil {
		return ErrQuarantined
	}
	key, ok := identity.MeasurementKey(f)
	if !ok || key != (identity.EventKey{Tenant: p.tenantID, Source: p.source, EventID: r.id}) || string(f["synthetic"]) != "true" || string(f["consent_decision_ref"]) != "null" {
		return ErrQuarantined
	}
	if p.source == "ssp" && string(f["event_type"]) == `"click"` {
		return anonymousClick(f)
	}
	if p.source == "ssp" {
		if string(f["event_type"]) != `"impression"` {
			return ErrQuarantined
		}
	} else if err := p.validOrder(ctx, tx, f); err != nil {
		return err
	}
	for _, k := range strings.Fields("schema_version tenant source event_id event_type auction_id imp_id bid_id currency amount_micros occurred_at received_at config_version policy_version experiment_version model_version consent_decision_ref synthetic") {
		if _, ok := f[k]; !ok {
			return ErrQuarantined
		}
		delete(f, k)
	}
	if len(f) != 0 {
		return ErrQuarantined
	}
	return nil
}

func (p *Projector) validOrder(ctx context.Context, tx *sql.Tx, f map[string]json.RawMessage) error {
	for _, name := range strings.Fields("auction_id imp_id bid_id config_version policy_version experiment_version model_version") {
		if string(f[name]) != "null" {
			return ErrQuarantined
		}
	}
	if string(f["event_type"]) == `"conversion"` {
		var gross int64
		if json.Unmarshal(f["amount_micros"], &gross) != nil || gross <= 0 {
			return ErrQuarantined
		}
		return nil
	}
	var id string
	if string(f["event_type"]) != `"refund"` || json.Unmarshal(f["conversion_event_id"], &id) != nil || len(id) != 64 {
		return ErrQuarantined
	}
	var body []byte
	err := tx.QueryRowContext(ctx, "SELECT payload FROM synthetic_event_outbox WHERE tenant_id=? AND event_id=UNHEX(?) AND state='acked'", p.tenant, id).Scan(&body)
	var parent map[string]json.RawMessage
	delete(f, "conversion_event_id")
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if json.Unmarshal(body, &parent) != nil || !identity.RefundOf(f, parent, identity.EventKey{Tenant: p.tenantID, Source: p.source, EventID: id}) {
		return ErrQuarantined
	}
	return nil
}

// Step processes only the next contiguous row. Readers serialize on the outbox
// row, without holding a ledger transaction through a remote call.
func (p *Projector) Step(ctx context.Context) (result error) {
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			result = errors.Join(result, e)
		}
	}()
	var r projectionRow
	err = tx.QueryRowContext(ctx, `SELECT seq,LOWER(HEX(event_id)),state,payload,digest FROM synthetic_event_outbox
 WHERE tenant_id=? AND seq=(SELECT ack+1 FROM synthetic_stream WHERE tenant_id=?) FOR UPDATE`, p.tenant, p.tenant).Scan(&r.seq, &r.id, &r.state, &r.data, &r.digest)
	if err != nil {
		return err
	}
	if r.state != "pending" {
		return ErrQuarantined
	}
	outcome := r.valid(ctx, tx, p)
	if outcome == nil {
		outcome = p.project(ctx, r)
	}
	if outcome != nil && !errors.Is(outcome, ErrQuarantined) {
		return outcome
	}
	state := "quarantined"
	if outcome == nil {
		res, e := tx.ExecContext(ctx, "UPDATE synthetic_stream SET ack=? WHERE tenant_id=? AND ack=?", r.seq, p.tenant, r.seq-1)
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errUnconfirmed
		}
		state = "acked"
	}
	if _, err = tx.ExecContext(ctx, "UPDATE synthetic_event_outbox SET state=? WHERE tenant_id=? AND seq=?", state, p.tenant, r.seq); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return outcome
}

func (p *Projector) project(ctx context.Context, r projectionRow) error {
	// Both identifiers are encoded from binary primary keys. Never interpolate
	// untrusted payload fields into the query.
	q := fmt.Sprintf("SELECT DISTINCT hex(payload) FROM synthetic_raw WHERE tenant='%s' AND source='%s' AND event_id='%s' LIMIT 2 FORMAT TabSeparated", p.tenantID, p.source, r.id)
	got, err := p.query(ctx, q)
	if err != nil {
		return err
	}
	if len(got) == 0 {
		b, err := json.Marshal(map[string]string{"tenant": p.tenantID, "source": p.source, "event_id": r.id, "payload": string(r.data)})
		if err != nil {
			return err
		}
		if _, err = p.query(ctx, "INSERT INTO synthetic_raw FORMAT JSONEachRow\n"+string(b)); err != nil {
			return err
		}
		got, err = p.query(ctx, q)
		if err != nil {
			return err
		}
	}
	if len(got) == 0 {
		return errUnconfirmed
	}
	if string(got) != strings.ToUpper(hex.EncodeToString(r.data))+"\n" {
		return ErrQuarantined
	}
	return nil
}

func (p *Projector) query(ctx context.Context, statement string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, strings.NewReader(statement))
	if err != nil {
		return nil, errUnconfirmed
	}
	req.SetBasicAuth("probe", p.password)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, errUnconfirmed
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.Body.Close() != nil || err != nil || resp.StatusCode != 200 || len(b) >= 1<<20 {
		return nil, errUnconfirmed
	}
	return b, nil
}

// Anonymous clicks carry neither billing fields nor attribution identifiers.
func anonymousClick(f map[string]json.RawMessage) error {
	for _, name := range strings.Fields("auction_id imp_id bid_id config_version policy_version experiment_version model_version consent_decision_ref") {
		if string(f[name]) != "null" {
			return ErrQuarantined
		}
	}
	if len(f) != 16 || !bytes.Equal(f["occurred_at"], f["received_at"]) {
		return ErrQuarantined
	}
	return nil
}
