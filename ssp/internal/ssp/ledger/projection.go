//go:build projectionlive

package ledger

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
	source             *Store
	client             *http.Client
	endpoint, password string
}

func (s *Store) SyntheticProjector(addr, password string) (*Projector, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || password == "" {
		return nil, errUnconfirmed
	}
	client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Projector{s, client, "http://" + addr + "/?wait_end_of_query=1", password}, nil
}

type projectionRow struct {
	seq          uint64
	id, state    string
	data, digest []byte
}

func (r projectionRow) valid(tenant string) bool {
	sum := sha256.Sum256(r.data)
	var f map[string]json.RawMessage
	if !bytes.Equal(r.digest, sum[:]) || json.Unmarshal(r.data, &f) != nil {
		return false
	}
	key, ok := identity.MeasurementKey(f)
	if !ok || key != (identity.EventKey{Tenant: tenant, Source: "ssp", EventID: r.id}) || string(f["event_type"]) != `"impression"` || string(f["synthetic"]) != "true" || string(f["consent_decision_ref"]) != "null" {
		return false
	}
	// No arbitrary metadata or identity fields may enter the synthetic projection.
	for _, k := range strings.Fields("schema_version tenant source event_id event_type auction_id imp_id bid_id currency amount_micros occurred_at received_at config_version policy_version experiment_version model_version consent_decision_ref synthetic") {
		if _, ok := f[k]; !ok {
			return false
		}
		delete(f, k)
	}
	return len(f) == 0
}

// Step processes only the next contiguous row. Readers serialize on the outbox
// row, without holding a ledger transaction through a remote call.
func (p *Projector) Step(ctx context.Context) error {
	s := p.source
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer rollback(tx)
	var r projectionRow
	err = tx.QueryRowContext(ctx, `SELECT seq,LOWER(HEX(event_id)),state,payload,digest FROM synthetic_event_outbox
 WHERE tenant_id=? AND seq=(SELECT ack+1 FROM synthetic_stream WHERE tenant_id=?) FOR UPDATE`, s.tenant, s.tenant).Scan(&r.seq, &r.id, &r.state, &r.data, &r.digest)
	if err != nil {
		return err
	}
	if r.state != "pending" {
		return ErrQuarantined
	}
	outcome := ErrQuarantined
	if r.valid(s.tenantID) {
		outcome = p.project(ctx, r)
	}
	if outcome != nil && !errors.Is(outcome, ErrQuarantined) {
		return outcome
	}
	state := "quarantined"
	if outcome == nil {
		res, e := tx.ExecContext(ctx, "UPDATE synthetic_stream SET ack=? WHERE tenant_id=? AND ack=?", r.seq, s.tenant, r.seq-1)
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			return errUnconfirmed
		}
		state = "acked"
	}
	if _, err = tx.ExecContext(ctx, "UPDATE synthetic_event_outbox SET state=? WHERE tenant_id=? AND seq=?", state, s.tenant, r.seq); err != nil {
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
	q := fmt.Sprintf("SELECT DISTINCT hex(payload) FROM synthetic_raw WHERE tenant='%s' AND source='ssp' AND event_id='%s' LIMIT 2 FORMAT TabSeparated", p.source.tenantID, r.id)
	got, err := p.query(ctx, q)
	if err != nil {
		return err
	}
	if len(got) == 0 {
		b, err := json.Marshal(map[string]string{"tenant": p.source.tenantID, "source": "ssp", "event_id": r.id, "payload": string(r.data)})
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
