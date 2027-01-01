//go:build consentlive && frequencylive

package consent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runPlan(t *testing.T, action, second, id string) [32]byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	test := "TestFrequencyBridge"
	if strings.Contains(action, "-") {
		test = "TestReturnBridge"
	}
	cmd := exec.CommandContext(ctx, os.Getenv("FREQUENCY_PLAN_BIN"), "-test.run=^"+test+"$")
	cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "PLAN_ACTION=" + action, "PLAN_SECOND=" + second, "PLAN_TICKET=" + id}
	cmd.Env = append(cmd.Env, "INBOX_SQL="+os.Getenv("DSP_SQL"), "INBOX_PASSWORD="+os.Getenv("DSP_PASSWORD"))
	if action == "withdrawn-plan" || !strings.HasSuffix(action, "plan") {
		cmd.Env = append(cmd.Env, "PAIR_VALKEY="+os.Getenv("PAIR_VALKEY"), "PAIR_PASSWORD="+os.Getenv("PAIR_PASSWORD"))
	}
	out, e := cmd.Output()
	if e != nil {
		t.Fatal("DSP", action, e)
	}
	var hold [32]byte
	must(t, json.NewDecoder(bytes.NewReader(out)).Decode(&hold))
	if !bytes.Contains(out, []byte("PASS\n")) {
		t.Fatal("missing DSP success")
	}
	return hold
}

func TestFrequencyPaired(t *testing.T) { pairedCase(t, "", "01000000000000000000000000000000") }
func TestFrequencyRefused(t *testing.T) {
	pairedCase(t, "refused-", "02000000000000000000000000000000")
}
func TestFrequencyWithdrawn(t *testing.T) {
	pairedCase(t, "withdrawn-", "03000000000000000000000000000000")
}

func pairedCase(t *testing.T, prefix, tenant string) {
	ctx := t.Context()
	base, _, key := fixture(t)
	base.Tenant = tenant
	a, b := replica(t, base, key), replica(t, base, key)
	must(t, a.Recover(ctx))
	second := strconv.FormatInt(time.Now().Unix()+6, 10)
	f := Frequency{Hold: runPlan(t, prefix+"plan", second, ""), Subject: [32]byte{31}, Seat: [16]byte{2}, Opportunity: [16]byte{3}, Auction: [16]byte{4}, Imp: [16]byte{5}, Generation: 8, Policy: 7, Revision: 8, Epoch: 9, Until: time.Now().UTC().Add(40 * time.Second).Truncate(time.Microsecond)}
	s, e := a.FrequencyScope(f)
	must(t, e)
	id := hex.EncodeToString(ticket(s))
	port, server, client := pinnedPeer(t, s, prefix == "withdrawn-", "DSP", "DSPFrequency", "", sha256.Sum256([]byte(f.body(s))), f.Hold, f.Until.UnixMicro())
	o, e := b.bindFrequency(f, port, server.Leaf, client)
	must(t, e)
	must(t, a.GrantFrequency(ctx, f))
	d, sig, e := a.Issue(ctx, s)
	must(t, e)
	u, e := b.Admit(ctx, s, d, sig)
	must(t, e)
	must(t, a.Finalize(ctx, u))
	if prefix != "" {
		checkRefusal(t, a, b, o, u, f, second, id, prefix)
		return
	}
	must(t, o.Send(ctx, u))
	if runPlan(t, "reserve", second, id) != f.Hold {
		t.Fatal("different plan")
	}
	if runPlan(t, "observe", second, id) != f.Hold {
		t.Fatal("changed recovery plan")
	}
	finish := beforeWithdrawal(t, second, id, f.Hold)
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	requireDenied(t, b, s)
	if o.Send(ctx, u) == nil {
		t.Fatal("reopened")
	}
	must(t, o.completeFrequency(ctx, s))
	finish()
	if runPlan(t, "closed", second, id) != f.Hold {
		t.Fatal("different plan")
	}
}

// The first digest is emitted only after authenticated HTTP acceptance and
// replay. Release the original verifier only after close and drain succeed.
func beforeWithdrawal(t *testing.T, second, id string, hold [32]byte) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 22*time.Second)
	cmd := exec.CommandContext(ctx, os.Getenv("FREQUENCY_PLAN_BIN"), "-test.run=^TestFrequencyBridge$")
	cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "PLAN_ACTION=history", "PLAN_SECOND=" + second, "PLAN_TICKET=" + id, "INBOX_SQL=" + os.Getenv("DSP_SQL"), "INBOX_PASSWORD=" + os.Getenv("DSP_PASSWORD"), "SSP_MARIADB_TEST_DSN=" + os.Getenv("SSP_MARIADB_TEST_DSN"), "FREQUENCY_SSP_BIN=" + os.Getenv("FREQUENCY_SSP_BIN")}
	in, e := cmd.StdinPipe()
	must(t, e)
	out, e := cmd.StdoutPipe()
	must(t, e)
	must(t, cmd.Start())
	waited := false
	t.Cleanup(func() {
		cancel()
		if !waited {
			if e := cmd.Wait(); e != nil {
				t.Error(e)
			}
		}
	})
	dec := json.NewDecoder(io.LimitReader(out, 4096))
	read := func() {
		var got [32]byte
		must(t, dec.Decode(&got))
		if got != hold {
			t.Fatal("wrong historical plan")
		}
	}
	read()
	return func() {
		must(t, json.NewEncoder(in).Encode(true))
		must(t, in.Close())
		read()
		_, e := io.Copy(io.Discard, out)
		must(t, e)
		waited = true
		must(t, cmd.Wait())
	}
}

func checkRefusal(t *testing.T, a, b *Synthetic, o *Outbound, u Admission, f Frequency, second, id, prefix string) {
	ctx := t.Context()
	s := u.expected
	if prefix == "withdrawn-" {
		if !errors.Is(o.Send(ctx, u), ErrPending) {
			t.Fatal("lost consent reply")
		}
		must(t, a.BeginDeny(ctx, s.SubjectRef))
		requireDenied(t, b, s)
		must(t, o.closeFrequency(ctx, s))
		if !errors.Is(o.completeFrequency(ctx, s), ErrPending) {
			t.Fatal("pending drained")
		}
		if runPlan(t, prefix+"closed", second, id) != f.Hold {
			t.Fatal("closed plan")
		}
		must(t, o.Reconcile(ctx, s))
		must(t, o.completeFrequency(ctx, s))
		return
	}
	must(t, o.Send(ctx, u))

	if runPlan(t, prefix+"reserve", second, id) != f.Hold {
		t.Fatal("sealed plan")
	}
	must(t, a.BeginDeny(ctx, s.SubjectRef))
	requireDenied(t, b, s)
	must(t, o.completeFrequency(ctx, s))
	if runPlan(t, prefix+"closed", second, id) != f.Hold {
		t.Fatal("closed plan")
	}
}
