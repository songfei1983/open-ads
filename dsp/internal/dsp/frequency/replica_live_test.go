//go:build frequencylive && budgetpair

package frequency

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

type replicaInput struct {
	Base    Request
	Epoch   [16]byte
	Key     string
	First   byte
	Tickets [10][32]byte
	Binding [32]byte
}

type replicaPipe struct {
	cmd    *exec.Cmd
	input  *json.Encoder
	output *json.Decoder
	stream io.Reader
}

func startReplica(t *testing.T, ctx context.Context, in replicaInput) replicaPipe {
	t.Helper()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHotReplica$")
	cmd.Env = []string{"FC_REPLICA=1", "GORACE=atexit_sleep_ms=0"}
	for _, name := range []string{"FREQUENCY_DSN", "PAIR_VALKEY", "PAIR_PASSWORD"} {
		cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
	}
	cmd.Stderr = os.Stderr
	w, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	child := replicaPipe{cmd, json.NewEncoder(w), json.NewDecoder(out), out}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		}
	})
	var pid int
	if child.input.Encode(in) != nil || child.output.Decode(&pid) != nil || pid != cmd.Process.Pid {
		t.Fatal("worker handshake")
	}
	return child
}

func TestHotReplica(t *testing.T) {
	if os.Getenv("FC_REPLICA") == "1" {
		serveReplica(t)
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db := liveDB(t)
	r := seed(t, db, 173)
	h, e := rebuildHot(ctx, db, hotClient(t), r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	var peers [2]replicaPipe
	for i := range peers {
		in := replicaInput{Base: r, Epoch: h.epoch, Key: h.key, First: byte(i*10 + 1)}
		for j := range in.Tickets {
			v := permitFixture(t, db, opportunity(r, in.First+byte(j)))
			in.Tickets[j] = v.ticket
			in.Binding = v.binding
		}
		peers[i] = startReplica(t, ctx, in)
	}
	for _, peer := range peers {
		if peer.input.Encode(true) != nil {
			t.Fatal("start")
		}
	}
	total := 0
	for _, peer := range peers {
		var n int
		if peer.output.Decode(&n) != nil {
			t.Fatal("worker admission")
		}
		total += n
	}
	if total != 3 {
		t.Fatal(total)
	}
	countRows(t, db, r, 3, 18)
	execLive(t, db, "UPDATE fc_guard SET gen=gen+1,policy_ver=policy_ver+1 WHERE tenant=?", r.Tenant[:])
	rotateReplicas(t, peers)
	countRows(t, db, r, 3, 18)
	t.Log("two DSP PIDs, 20 attempts, three holds; generation + policy rotated; old view denied")
}

func serveReplica(t *testing.T) {
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	var in replicaInput
	var rebuild bool
	db := liveDB(t)
	ctx := t.Context()
	c := hotClient(t)
	if dec.Decode(&in) != nil {
		t.Fatal("input")
	}
	h := hotView{cache: c, key: in.Key, epoch: in.Epoch}
	n := raceReplica(t, db, in, h, dec, enc)
	if enc.Encode(n) != nil || dec.Decode(&rebuild) != nil {
		t.Fatal("rotation")
	}
	q := opportunity(in.Base, in.First+30)
	if _, e := rebuildHot(ctx, db, c, q, q.Earliest); !errors.Is(e, ErrPlan) {
		t.Fatal("old policy", e)
	}
	q.Generation++
	q.PolicyVersion++
	recoverEpoch(t, db, h, q, rebuild)
	if enc.Encode(true) != nil {
		t.Fatal("ack")
	}
}

func rotateReplicas(t *testing.T, peers [2]replicaPipe) {
	for i := 1; i >= 0; i-- {
		peer := peers[i]
		var ok bool
		if peer.input.Encode(i == 1) != nil || peer.output.Decode(&ok) != nil || !ok {
			t.Fatal("worker epoch", i)
		}
		if _, err := io.Copy(io.Discard, peer.stream); err != nil {
			t.Fatal(err)
		}
		if err := peer.cmd.Wait(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReplicaTenantScope(t *testing.T) {
	db := liveDB(t)
	ctx := t.Context()
	a, b := seed(t, db, 174), seed(t, db, 175)
	ha, e := rebuildHot(ctx, db, hotClient(t), a, a.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	hb, e := rebuildHot(ctx, db, hotClient(t), b, b.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	v := permitFixture(t, db, b)
	if _, err := reservePlan(ctx, db, b, b.Earliest, hotPermit{v, ha}); !errors.Is(err, errHot) {
		t.Fatal("tenant swap", err)
	}
	for _, pair := range []struct {
		q Request
		g hotPermit
	}{{a, hotPermit{permitFixture(t, db, a), ha}}, {b, hotPermit{v, hb}}} {
		if _, err := reservePlan(ctx, db, pair.q, pair.q.Earliest, pair.g); err != nil {
			t.Fatal(err)
		}
		countRows(t, db, pair.q, 1, 6)
	}
}

func recoverEpoch(t *testing.T, db *sql.DB, h hotView, q Request, rebuild bool) {
	ctx, c := t.Context(), h.cache
	if rebuild {
		var fired atomic.Bool
		x, err := rebuildHot(ctx, commitDB(t, true, &fired), c, q, q.Earliest)
		if !fired.Load() || err == nil || x.key != "" {
			t.Fatal("lost epoch acknowledgement")
		}
		return
	}
	v := permitFixture(t, db, q)
	if _, e := reservePlan(ctx, db, q, q.Earliest, hotPermit{v, h}); !errors.Is(e, errHot) {
		t.Fatal("old epoch", e)
	}
	fresh, e := rebuildHot(ctx, db, c, q, q.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = reservePlan(ctx, db, q, q.Earliest, hotPermit{v, fresh}); !errors.Is(e, errCapacity) {
		t.Fatal("reset after recovery", e)
	}
}

func raceReplica(t *testing.T, db *sql.DB, in replicaInput, h hotView, dec *json.Decoder, enc *json.Encoder) int {
	db.SetMaxOpenConns(len(in.Tickets))
	ready := make(chan struct{}, len(in.Tickets))
	start := make(chan struct{})
	results := make(chan error, len(in.Tickets))
	ctx := t.Context()
	for i, key := range in.Tickets {
		go func() {
			q := opportunity(in.Base, in.First+byte(i))
			ready <- struct{}{}
			select {
			case <-ctx.Done():
				return
			case <-start:
			}
			_, err := reservePlan(ctx, db, q, q.Earliest, hotPermit{permit{key, in.Binding}, h})
			results <- err
		}()
	}
	for range in.Tickets {
		<-ready
	}
	var goNow bool
	if enc.Encode(os.Getpid()) != nil || dec.Decode(&goNow) != nil || !goNow {
		t.Fatal("barrier")
	}
	close(start)
	n := 0
	for range in.Tickets {
		err := <-results
		if err == nil {
			n++
		} else if !errors.Is(err, errCapacity) {
			t.Fatal(err)
		}
	}
	return n
}
