//go:build consentlive && frequencylive

package consent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/consenttest"
)

type batchProofs struct {
	dir  string
	pins json.RawMessage
	key  [32]byte
}

func (b *batchProofs) twentyDSP(t *testing.T, mode, second string, tickets []string) [20][32]byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 26*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("FREQUENCY_PLAN_BIN"), "-test.run=^TestFrequencyTwentyBridge$", "-test.coverprofile="+filepath.Join(filepath.Dir(os.Getenv("FREQUENCY_PLAN_BIN")), "issue-"+mode+".out"))
	cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "INBOX_SQL=" + os.Getenv("DSP_SQL"), "INBOX_PASSWORD=" + os.Getenv("DSP_PASSWORD"), "PLAN_ACTION=" + mode, "PLAN_SECOND=" + second, "PLAN_TICKET=" + strings.Join(tickets, ",")}
	cmd.Env = append(cmd.Env, "PROOF_DIR="+b.dir, "PAIR_VALKEY="+os.Getenv("PAIR_VALKEY"), "PAIR_PASSWORD="+os.Getenv("PAIR_PASSWORD"))
	if mode == "reserve" {
		cmd.Env = append(cmd.Env, "PAIR_TARGET="+os.Getenv("PAIR_TARGET"))
		rand.Read(b.key[:])
		cmd.Stdin = bytes.NewReader(b.key[:])
	}
	if mode == "billing" {
		cmd.Env = append(cmd.Env, "PAIR_DROP="+os.Getenv("PAIR_DROP"))
		cmd.Stdin = bytes.NewReader(append(b.key[:], b.pins...))
	}
	if mode == "reserve" || mode == "billing" || mode == "retire" {
		cmd.Env = append(cmd.Env, "SSP_MARIADB_TEST_DSN="+os.Getenv("SSP_MARIADB_TEST_DSN"))
	}
	if mode == "closed" {
		cmd.Stdin = bytes.NewReader(b.pins)
	}
	out, e := cmd.Output()
	if e != nil || !bytes.Contains(out, []byte("PASS\n")) {
		t.Fatalf("DSP %s: %v", mode, e)
	}
	var result struct {
		Holds [20][32]byte
		Pins  json.RawMessage
	}
	must(t, json.NewDecoder(bytes.NewReader(out)).Decode(&result))
	if mode == "reserve" {
		b.pins = result.Pins
		b.readTiming(t)
	}
	return result.Holds
}

func TestFrequencyTwenty(t *testing.T) {
	ctx := t.Context()
	base, _, key := fixture(t)
	base.Tenant = "04000000000000000000000000000000"
	a, b := replica(t, base, key), replica(t, base, key)
	must(t, a.Recover(ctx))
	second := strconv.FormatInt(time.Now().Unix()+12, 10)
	batch := batchProofs{dir: t.TempDir()}
	holds := batch.twentyDSP(t, "plan", second, nil)
	f := Frequency{Subject: [32]byte{31}, Seat: [16]byte{2}, Imp: [16]byte{5}, Generation: 8, Policy: 7, Revision: 8, Epoch: 9, Until: time.Now().UTC().Add(40 * time.Second).Truncate(time.Microsecond)}
	var pins [20]consenttest.FrequencyPin
	var grants [20]Frequency
	var u [20]Admission
	var ids [20]string
	for i, h := range holds {
		f.Opportunity[0], f.Auction[0], f.Hold = byte(i+1), byte(i+1), h
		grants[i] = f
		must(t, a.GrantFrequency(ctx, f))
		s, e := a.FrequencyScope(f)
		must(t, e)
		d, sig, e := a.Issue(ctx, s)
		must(t, e)
		u[i], e = b.Admit(ctx, s, d, sig)
		must(t, e)
		ids[i] = hex.EncodeToString(ticket(s))
		pins[i] = consenttest.FrequencyPin{Ticket: ids[i], Digest: sha256.Sum256([]byte(f.body(s))), Hold: h}
	}
	port, server, client := pinnedPeer(t, u[0].expected, false, "DSP", "DSPFrequency", "", [32]byte{}, [32]byte{}, f.Until.UnixMicro(), pins[:]...)
	var peers [20]*Outbound
	for i, g := range grants {
		o, e := b.bindFrequency(g, port, server.Leaf, client)
		must(t, e)
		peers[i] = o
		must(t, a.Finalize(ctx, u[i]))
		e = o.Send(ctx, u[i])
		if i == 0 {
			if !errors.Is(e, ErrPending) {
				t.Fatal("missing lost reply", e)
			}
		} else {
			must(t, e)
		}
	}
	if batch.twentyDSP(t, "reserve", second, ids[:]) != holds {
		t.Fatal("plan changed")
	}
	must(t, a.BeginDeny(ctx, u[0].expected.SubjectRef))
	for i, o := range peers {
		if !errors.Is(o.completeFrequency(ctx, u[i].expected), ErrPending) {
			t.Fatal("unknown drained", i)
		}
	}
	verifyTwentyManifest(t, a, u)
	must(t, peers[0].Reconcile(ctx, u[0].expected))
	must(t, peers[0].completeFrequency(ctx, u[0].expected))
	if batch.twentyDSP(t, "closed", second, ids[:]) != holds || batch.twentyDSP(t, "billing", second, ids[:]) != holds || (os.Getenv("PAIR_RETIRE") == "1" && batch.twentyDSP(t, "retire", second, ids[:]) != holds) {
		t.Fatal("billing plan drift")
	}
	t.Log("20 pinned receipts, 3 actual SSP winners, 3 accepted and replayed (1 HTTP reply lost), 17 no-bids sealed and returned, 20 closures, 3 historical frequency commits, 3 signed outbox charges / 21 micros (rollback, lost 204 and replay)")
}

func verifyTwentyManifest(t *testing.T, a *Synthetic, u [20]Admission) {
	t.Helper()
	for i, v := range u {
		s := v.expected
		var state string
		must(t, a.db.QueryRowContext(t.Context(), `SELECT d.handoff_state FROM synthetic_frequency_drain d
 JOIN synthetic_frequency_ack k USING(tenant,subject_ref,deny_epoch,scope_ticket)
 WHERE d.tenant=? AND d.subject_ref=? AND d.deny_epoch=? AND d.scope_ticket=? AND k.body_digest=UNHEX(?)`, s.Tenant, s.SubjectRef, s.DenyEpoch+1, ticket(s), s.NormalizedDigest).Scan(&state))
		if (i == 0 && state != "sending") || (i != 0 && state != "delivered") {
			t.Fatal("manifest", i, state)
		}
		if a.transition(t.Context(), v, true) == nil {
			t.Fatal("reclaimed")
		}
	}
}

func (b *batchProofs) readTiming(t *testing.T) {
	arm := os.Getenv("PAIR_TARGET")
	if arm == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(b.dir, "timing.json"))
	must(t, err)
	var stats struct {
		Match, Handler, Auction [3]int64
		Set                     [16]byte
		Recalled, Eligible      int
	}
	must(t, json.Unmarshal(data, &stats))
	expected := 20
	if arm == "scan" {
		expected = 400
	}
	if stats.Eligible != 20 || stats.Recalled != expected || stats.Handler[0] <= 0 || stats.Auction[0] <= 0 || stats.Match[0] <= 0 {
		t.Fatal("missing paired measurements")
	}
	t.Logf("target=%s sent=20 eligible=%d recalled=%d set=%x match_ns=%v handler_ns=%v auction_ns=%v", arm, stats.Eligible, stats.Recalled, stats.Set, stats.Match, stats.Handler, stats.Auction)
}
