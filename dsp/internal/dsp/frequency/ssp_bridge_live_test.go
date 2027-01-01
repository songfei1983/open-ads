//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

func supplyDB(t *testing.T) *sql.DB {
	dsn := os.Getenv("SSP_MARIADB_TEST_DSN")
	cfg, e := mysql.ParseDSN(dsn)
	if e != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.DBName != "frequency_supply" {
		t.Fatal("isolated supply required")
	}
	db, e := sql.Open("mysql", dsn)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func supplyPlan(t *testing.T, q Request, c *coordinator, codec *lease.TokenCodec) synthetic.FrequencyAuction {
	plan, err := Build(q)
	if err != nil {
		t.Fatal(err)
	}
	id, err := preparedID(t.Context(), c.db, q, 7)
	if err != nil {
		t.Fatal(err)
	}
	p := synthetic.FrequencyAuction{Tenant: fmt.Sprintf("%x", q.Tenant), Auction: fmt.Sprintf("%x", q.Auction), Imp: fmt.Sprintf("%x", q.Imp), Bid: fmt.Sprintf("%x", q.Bid.Bid), Seat: seat, Opportunity: q.Opportunity, Hold: receiptID(q, plan), Generation: q.Generation, Policy: q.PolicyVersion, Earliest: q.Earliest, Deadline: q.Deadline}
	p.Verify = func(ref string) bool {
		v, e := codec.Open(ref, time.Now())
		return e == nil && v.TenantID == p.Tenant && v.AuctionID == p.Auction && v.BidID == p.Bid && v.ImpressionID == p.Imp && v.LineItemID == fmt.Sprintf("%x", c.dedicatedLine) && v.Currency == "USD" && v.ReservedMicros == 7 && v.ReservationID == id
	}
	return p
}

// Tee the handler's actual bytes without constructing any bid or outcome.
type observationWriter struct {
	http.ResponseWriter
	body   bytes.Buffer
	status int
}

func (w *observationWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *observationWriter) Write(b []byte) (int, error) {
	if w.body.Len()+len(b) <= 16384 {
		w.body.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

type observations struct {
	wire, winners sync.Map
	pins          map[string]registration
}

func (o *observations) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if id == "" {
			next.ServeHTTP(w, r)
			return
		}
		dst := &observationWriter{ResponseWriter: w, status: 200}
		h := r.Header.Clone()
		begin := time.Now()
		next.ServeHTTP(dst, r)
		elapsed := time.Since(begin)
		var res wireBid
		if dst.status != http.StatusOK || json.Unmarshal(dst.body.Bytes(), &res) == nil {
			res.handler = elapsed
			res.status = dst.status
			res.header = h
			o.wire.Store(id, res)
		}
	})
}

func runSupply(t *testing.T, db *sql.DB, p synthetic.FrequencyAuction, key, origin string, o *observations) (wireBid, error) {
	h, e := p.Handler(db, origin, key)
	if e != nil {
		return wireBid{}, e
	}
	srv, abort := exposureServer(t, h)
	trigger := func() (int, []byte) { return triggerAuction(t, srv) }
	start := time.Now()
	status, token := trigger()
	elapsed := time.Since(start)
	v, ok := o.wire.LoadAndDelete(p.Auction)
	if !ok {
		return wireBid{}, fmt.Errorf("no observed response status=%d", status)
	}
	res := v.(wireBid)
	res.elapsed = elapsed
	if code, b := trigger(); code != 409 || len(b) != 0 {
		return res, fmt.Errorf("reissued")
	}
	if len(res.SeatBid) == 0 && status == 204 && len(token) == 0 {
		return res, nil
	}
	if len(res.SeatBid) != 1 || status != 200 || len(token) == 0 {
		return res, fmt.Errorf("unexpected SSP=%d DSP=%d seats=%d", status, res.status, len(res.SeatBid))
	}
	source := p.SourceKey()
	hash := sha256.Sum256(token)
	var one int
	err := db.QueryRowContext(t.Context(), "SELECT 1 FROM fc_gate WHERE tenant_id=UNHEX(?) AND opportunity=? AND hold_ref=? AND gen=? AND policy_ver=? AND binding=? AND upper_ns=? AND issued_ns<=? AND source_key=?", p.Tenant, p.Opportunity[:], p.Hold[:], p.Generation, p.Policy, hash[:], p.Deadline.UnixNano(), p.Earliest.UnixNano(), source[:]).Scan(&one)
	if err == nil && len(res.SeatBid[0].Bid) == 1 {
		o.winners.Store(p.Auction, exposure{abort, srv, h, p, token, res.SeatBid[0].Bid[0].Ext.Token})
	}
	return res, err
}

func runAuctions(t *testing.T, db *sql.DB, plans [20]synthetic.FrequencyAuction, key, origin string, obs *observations) <-chan wireBid {
	rejectUnauthorizedSupply(t, db, plans[0], key, origin, obs)
	start := make(chan struct{})
	results := make(chan wireBid, 20)
	var done sync.WaitGroup
	for i, p := range plans {
		done.Add(1)
		go func() {
			defer done.Done()
			<-start
			out, err := runSupply(t, db, p, key, origin, obs)
			if err != nil {
				t.Errorf("supply %d: %v", i, err)
			}
			out.index = i
			results <- out
		}()
	}
	close(start)
	done.Wait()
	obs.pins = make(map[string]registration)
	exposeWinners(t, db, obs)

	return results
}

func rejectUnauthorizedSupply(t *testing.T, db *sql.DB, p synthetic.FrequencyAuction, key, origin string, obs *observations) {
	if _, err := p.Handler(db, "http://outside.invalid:80", key); err == nil {
		t.Fatal("non-local endpoint")
	}
	invalid := p
	invalid.Tenant = "bad"
	if _, err := invalid.Handler(db, origin, key); err == nil {
		t.Fatal("bad tenant")
	}
	if res, e := runSupply(t, db, p, "wrong", origin, obs); e != nil || res.status != 401 {
		t.Fatal("signature", res.status, e)
	}
	p.Imp = "wrong"
	if res, e := runSupply(t, db, p, key, origin, obs); e != nil || res.status != 400 {
		t.Fatal("wrong imp", res.status, e)
	}
	var n int
	if e := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM fc_gate WHERE tenant_id=UNHEX(?)", p.Tenant).Scan(&n); e != nil || n != 0 {
		t.Fatal("unexpected registration", n, e)
	}
}

func exposureServer(t *testing.T, h *synthetic.FrequencySession) (*httptest.Server, *atomic.Bool) {
	abort := new(atomic.Bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(abortAccepted{w, abort}, r) }))
	t.Cleanup(srv.Close)
	if _, _, e := h.Registration(); e == nil {
		t.Error("premature registration")
	}
	if _, e := h.Terminal(t.Context()); e == nil {
		t.Error("premature proof")
	}
	if (exposure{srv: srv}).send(t.Context(), nil, "", path) != 403 {
		t.Error("early access")
	}
	return srv, abort
}

func triggerAuction(t *testing.T, srv *httptest.Server) (int, []byte) {

	r, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/auction", nil)
	if err != nil {
		return 0, nil
	}
	resp, err := srv.Client().Do(r)
	if err != nil {
		return 0, nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if resp.Body.Close() != nil || err != nil {
		return 0, nil
	}
	return resp.StatusCode, b
}
