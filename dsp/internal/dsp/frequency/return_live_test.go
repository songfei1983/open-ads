//go:build frequencylive && budgetpair

package frequency

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func returnCase(t *testing.T, full bool) (*coordinator, Request, permit) {
	db := liveDB(t)
	r, e := prepare(t.Context(), db, budgetRequest(t, db), 7)
	if e != nil {
		t.Fatal(e)
	}
	want := dualReady
	if full {
		for i := byte(10); i < 13; i++ {
			book(t, db, opportunity(r, i))
		}
		want = compensationCandidate
	}
	v := permitFixture(t, db, r)
	c := budgetPair(t, db, r, false)
	id, e := preparedID(t.Context(), db, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	grants := make([]lease.LeaseGrant, 0, 2)
	for _, d := range risks(r, 7) {
		grants = append(grants, lease.LeaseGrant{ScopeID: d.ScopeID, LeaseID: lease.SyntheticLeaseID(id, d.ScopeID), Available: 100, ExpiresAt: time.Now().Add(time.Minute), RetainUntil: time.Now().Add(10 * time.Minute)})
	}
	if e = c.budget.InstallRuntimeGrants(t.Context(), grants, []bool{true, true}); e != nil {
		t.Fatal(e)
	}
	if c.enterPrepared(t.Context(), r, v, 7) != want {
		t.Fatal("setup")
	}
	return c, r, v
}
func TestReturnOnce(t *testing.T) {
	c, r, v := returnCase(t, true)
	ctx := t.Context()
	bad := v
	bad.ticket[0]++
	if c.returnRisk(ctx, r, bad, false) || c.returnRisk(ctx, badTenant(r), v, false) || c.returnRisk(ctx, r, v, true) {
		t.Fatal("false receipt")
	}
	balances(t, c, r, 93)
	other := budgetPair(t, liveDB(t), r, false)
	done := make(chan bool, 2)
	for _, w := range []*coordinator{c, other} {
		go func() { done <- w.returnRisk(ctx, r, v, false) }()
	}
	first := <-done
	if first == <-done {
		t.Fatal("expected one writer")
	}
	fresh := budgetPair(t, liveDB(t), r, false)
	if fresh.returnRisk(ctx, r, v, false) || !fresh.returnRisk(ctx, r, v, true) || c.enterPrepared(ctx, r, v, 7) != observeOnly {
		t.Fatal("lookup only")
	}
	balances(t, c, r, 100)
}
func TestReturnFence(t *testing.T) {
	for _, full := range []bool{false, true} {
		c, r, v := returnCase(t, full)
		if full {
			if _, e := c.db.ExecContext(t.Context(), "UPDATE fc_guard SET gen=gen+1 WHERE tenant=?", r.Tenant[:]); e != nil {
				t.Fatal(e)
			}
		}
		if c.returnRisk(t.Context(), r, v, false) {
			t.Fatal("ready or stale")
		}
		balances(t, c, r, 93)
	}
}

func TestReturnLostCommit(t *testing.T) {
	c, r, v := returnCase(t, true)
	var fired atomic.Bool
	fault := budgetPair(t, commitDB(t, true, &fired), r, false)
	ctx := t.Context()
	if fault.returnRisk(ctx, r, v, false) || !fired.Load() {
		t.Fatal("commit fault")
	}
	waitForGuard(t, c.db, r)
	if c.returnRisk(ctx, r, v, true) || c.returnRisk(ctx, r, v, false) {
		t.Fatal("uncertain dispatch")
	}
	balances(t, c, r, 93)
}

// Forward AUTH and EVAL to the real server. Drop only the terminal reply.
func TestReturnLostValkeyReply(t *testing.T) {
	c, r, v := returnCase(t, true)
	addr := os.Getenv("PAIR_VALKEY")
	listener, e := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if err := listener.Close(); err != nil {
			t.Error(err)
		}
	}()
	got := make(chan bool, 1)
	go dropReply(t, listener, addr, got)
	t.Setenv("PAIR_VALKEY", listener.Addr().String())
	proxy := budgetPair(t, liveDB(t), r, false)
	ctx := t.Context()
	if proxy.returnRisk(ctx, r, v, false) {
		t.Fatal("unexpected confirmation")
	}
	select {
	case ok := <-got:
		if !ok {
			t.Fatal("missing remote confirmation")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("proxy timeout")
	}
	t.Setenv("PAIR_VALKEY", addr)
	fresh := budgetPair(t, liveDB(t), r, false)
	if !fresh.returnRisk(ctx, r, v, true) || fresh.returnRisk(ctx, r, v, false) {
		t.Fatal("unknown retried")
	}
	balances(t, c, r, 100)
}

func dropReply(t *testing.T, listener net.Listener, addr string, got chan<- bool) {
	ok := false
	defer func() { got <- ok }()
	front, err := listener.Accept()
	if err != nil {
		return
	}
	defer func() {
		if err := front.Close(); err != nil {
			t.Error(err)
		}
	}()
	back, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "tcp", addr)
	if err != nil {
		return
	}
	defer func() {
		if err := back.Close(); err != nil {
			t.Error(err)
		}
	}()
	if back.SetDeadline(time.Now().Add(3*time.Second)) != nil {
		return
	}
	go func() {
		if _, err := io.Copy(back, front); err != nil {
			return
		}
	}()
	reader := bufio.NewReader(back)
	line, err := reader.ReadString('\n')
	if err != nil || line != "+OK\r\n" {
		return
	}
	if _, err = io.WriteString(front, line); err != nil {
		return
	}
	var reply [14]byte
	_, err = io.ReadFull(reader, reply[:])
	ok = err == nil && string(reply[:]) == "$8\r\nreturned\r\n"
}

// Damage only the second isolated runtime generation. Neither scope may move.
func TestReturnStaleRuntime(t *testing.T) {
	c, r, v := returnCase(t, true)
	client := &valkey.Client{Address: os.Getenv("PAIR_VALKEY"), Password: os.Getenv("PAIR_PASSWORD"), Timeout: time.Second}
	defer func() {
		if e := client.Close(); e != nil {
			t.Error(e)
		}
	}()
	ctx := t.Context()
	id, e := preparedID(ctx, c.db, r, 7)
	if e != nil {
		t.Fatal(e)
	}
	key := fmt.Sprintf("dsp:budget:runtime:{%x}:%s", r.Tenant, lease.SyntheticLeaseID(id, risks(r, 7)[1].ScopeID))
	if _, e = client.Do(ctx, "HSET", key, "server_run_id", "stale"); e != nil {
		t.Fatal(e)
	}
	if c.returnRisk(ctx, r, v, false) || c.returnRisk(ctx, r, v, true) {
		t.Fatal("stale generation")
	}
	for _, d := range risks(r, 7) {
		k := fmt.Sprintf("dsp:budget:runtime:{%x}:%s", r.Tenant, lease.SyntheticLeaseID(id, d.ScopeID))
		for field, want := range map[string]string{"available_micros": "93", "held_micros": "7"} {
			if got, e := client.Do(ctx, "HGET", k, field); e != nil || got != want {
				t.Fatal(field, got, e)
			}
		}
	}
}
