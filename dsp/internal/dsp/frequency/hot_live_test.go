//go:build frequencylive && budgetpair

package frequency

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func hotClient(t *testing.T) *valkey.Client {
	c := &valkey.Client{Address: os.Getenv("PAIR_VALKEY"), Password: os.Getenv("PAIR_PASSWORD"), Timeout: time.Second}
	if !strings.HasPrefix(c.Address, "127.0.0.1:") || c.Password == "" {
		t.Fatal("isolated Valkey required")
	}
	t.Cleanup(func() {
		if e := c.Close(); e != nil {
			t.Error(e)
		}
	})
	return c
}
func TestHotTwenty(t *testing.T) {
	dbs := []*sql.DB{liveDB(t), liveDB(t)}
	r := seed(t, dbs[0], 161)
	ctx := t.Context()
	c := hotClient(t)
	h, e := rebuildHot(ctx, dbs[0], c, r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	start := make(chan struct{})
	result := make(chan error, 20)
	for i := range 20 {
		q := opportunity(r, byte(i+1))
		v := permitFixture(t, dbs[0], q)
		go func() { <-start; _, err := reservePlan(ctx, dbs[i%2], q, q.Earliest, hotPermit{v, h}); result <- err }()
	}
	close(start)
	wins := 0
	for range 20 {
		if err := <-result; err == nil {
			wins++
		} else if !errors.Is(err, errCapacity) {
			t.Fatal(err)
		}
	}
	if wins != 3 {
		t.Fatal(wins)
	}
	countRows(t, dbs[0], r, 3, 18)
	t.Log("20 contenders, 3 holds / 17 capacity denials, six windows")
}

type loseHot struct{ *valkey.Client }

func (c loseHot) Do(ctx context.Context, args ...string) (any, error) {
	_, e := c.Client.Do(ctx, args...)
	if e != nil {
		return nil, e
	}
	return nil, context.DeadlineExceeded
}
func TestHotRebuild(t *testing.T) {
	db, other := liveDB(t), liveDB(t)
	r := seed(t, db, 162)
	ctx := t.Context()
	c := hotClient(t)
	v := permitFixture(t, db, r)
	h, e := rebuildHot(ctx, db, c, r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	deny := func(a hotView) {
		if _, err := reservePlan(ctx, db, r, r.Earliest, hotPermit{v, a}); err == nil {
			t.Fatal("unsafe admission")
		}
	}
	if _, err := v.reserve(ctx, db, r, r.Earliest); !errors.Is(err, errHot) {
		t.Fatal("cache bypass", err)
	}
	lost := h
	lost.cache = loseHot{c}
	deny(lost)
	deny(h)
	countRows(t, db, r, 0, 0)
	next, e := rebuildHot(ctx, other, hotClient(t), r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	deny(h)
	if _, e = c.Do(ctx, "DEL", next.key); e != nil {
		t.Fatal(e)
	}
	deny(next)
	next, e = rebuildHot(ctx, other, c, r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Do(ctx, "HSET", next.key, "run", "old"); e != nil {
		t.Fatal(e)
	}
	deny(next)
	countRows(t, db, r, 0, 0)
}
func TestHotCommitUnknown(t *testing.T) {
	for _, after := range []bool{false, true} {
		db := liveDB(t)
		ctx := t.Context()
		r := seed(t, db, 163)
		c := hotClient(t)
		h, e := rebuildHot(ctx, db, c, r, r.Earliest)
		if e != nil {
			t.Fatal(e)
		}
		v := permitFixture(t, db, r)
		var fired atomic.Bool
		if _, err := reservePlan(ctx, commitDB(t, after, &fired), r, r.Earliest, hotPermit{v, h}); err == nil || !fired.Load() {
			t.Fatal("commit fault")
		}
		waitForGuard(t, db, r)
		if after {
			countRows(t, db, r, 1, 6)
		} else {
			countRows(t, db, r, 0, 0)
		}
		next, e := rebuildHot(ctx, liveDB(t), hotClient(t), r, r.Earliest)
		if e != nil {
			t.Fatal(e)
		}
		if after {
			if _, err := reservePlan(ctx, db, r, r.Earliest, hotPermit{v, next}); err == nil {
				t.Fatal("reissued")
			}
			if _, err := rebuildHot(ctx, db, c, r, r.Deadline.Add(time.Hour)); err == nil {
				t.Fatal("pending reset")
			}
			countRows(t, db, r, 1, 6)
		}
	}
}

func TestHotGuard(t *testing.T) {
	ctx := t.Context()
	db := liveDB(t)
	r := seed(t, db, 164)
	c := hotClient(t)
	bad := r
	bad.Generation++
	if _, e := rebuildHot(ctx, db, c, bad, bad.Earliest); e == nil {
		t.Fatal("generation")
	}
	if _, e := rebuildHot(ctx, db, nil, r, r.Earliest); e == nil {
		t.Fatal("missing client")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := rebuildHot(cancelled, db, c, r, r.Earliest); e == nil {
		t.Fatal("cancelled")
	}
	if _, e := rebuildHot(ctx, db, loseHot{c}, r, r.Earliest); e == nil {
		t.Fatal("lost install")
	}
	h, e := rebuildHot(ctx, db, c, r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	v := permitFixture(t, db, r)
	if _, e = c.Do(ctx, "PEXPIREAT", h.key, "1"); e != nil {
		t.Fatal(e)
	}
	if _, e = reservePlan(ctx, db, r, r.Earliest, hotPermit{v, h}); e == nil {
		t.Fatal("expired")
	}
	execLive(t, db, "UPDATE fc_guard SET frozen=1 WHERE tenant=?", r.Tenant[:])
	if _, e = rebuildHot(ctx, db, c, r, r.Earliest); e == nil {
		t.Fatal("frozen")
	}
	countRows(t, db, r, 0, 0)
}

func TestHotHistory(t *testing.T) {
	db := liveDB(t)
	r := seed(t, db, 165)
	ctx := t.Context()
	c := hotClient(t)
	h, e := rebuildHot(ctx, db, c, r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	a := trustedFixture{}
	s := settler{db, a}
	for i := range 3 {
		q := opportunity(r, byte(i+1))
		if _, err := reservePlan(ctx, db, q, q.Earliest, hotPermit{permitFixture(t, db, q), h}); err != nil {
			t.Fatal(err)
		}
	}
	restartHot(t, h)
	if os.Getenv("HOT_RESTART_DIR") != "" {
		newClient := hotClient(t)
		h.cache = newClient
		if old, err := newClient.Do(ctx, "HGET", h.key, "run"); err != nil || old == nil {
			t.Fatal("snapshot not restored", err)
		}
	}
	q := opportunity(r, 4)
	v := permitFixture(t, db, q)
	if _, err := reservePlan(ctx, db, q, q.Earliest, hotPermit{v, h}); !errors.Is(err, errHot) {
		t.Fatal("obsolete cache", err)
	}
	first := opportunity(r, 1)
	if _, err := s.consume(ctx, first, a.add(t, first, 1, accepted, r.Earliest)); err != nil {
		t.Fatal(err)
	}
	peer := liveDB(t)
	next, e := rebuildHot(ctx, peer, hotClient(t), r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	if _, err := reservePlan(ctx, peer, q, q.Earliest, hotPermit{v, next}); !errors.Is(err, errCapacity) {
		t.Fatal("lost historical count", err)
	}
	countRows(t, db, r, 3, 18)
}

// Optional external harness restarts its own container between these barriers.
// Without it, exercise loss of the connection.
func restartHot(t *testing.T, h hotView) {
	c := h.cache.(*valkey.Client)
	if os.Getenv("HOT_RESTART_DIR") != "" {
		if _, err := c.Do(t.Context(), "SAVE"); err != nil {
			t.Fatal(err)
		}
	}
	if e := c.Close(); e != nil {
		t.Fatal(e)
	}
	dir := os.Getenv("HOT_RESTART_DIR")
	if dir == "" {
		return
	}
	if e := os.WriteFile(dir+"/ready", []byte("ready"), 0600); e != nil {
		t.Fatal(e)
	}
	until := time.Now().Add(35 * time.Second)
	for time.Now().Before(until) {
		if _, e := os.Stat(dir + "/done"); e == nil {
			t.Log("isolated Valkey restarted")
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("restart timeout")
}

func TestHotEpochLostOK(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	r := seed(t, db, 166)
	c := hotClient(t)
	h, e := rebuildHot(ctx, db, c, r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	var fired atomic.Bool
	next, e := rebuildHot(ctx, commitDB(t, true, &fired), c, r, r.Earliest)
	if e == nil || next.key != "" || !fired.Load() {
		t.Fatal("unknown epoch published")
	}
	waitForGuard(t, db, r)
	if _, e = reservePlan(ctx, db, r, r.Earliest, hotPermit{permitFixture(t, db, r), h}); !errors.Is(e, errHot) {
		t.Fatal("old epoch", e)
	}
	countRows(t, db, r, 0, 0)
}
