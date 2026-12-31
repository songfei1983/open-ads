//go:build frequencylive && (frequencypair || frequencybridge)

package frequency

import (
	"context"
	"encoding/json"
	"fmt"
	p "github.com/songfei1983/open-ads/identity/frequencyproof"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

// A private inherited pipe pins the synthetic issuer before the first
// impression or seal. Neither a key nor a registration comes from the proof.
func pairIssuer(t *testing.T, r Request, route p.Route, mode string) signedAuthority {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("FREQUENCY_SSP_BIN"), "-test.run=^TestFrequencyIssuer$")
	cmd.Env = []string{"FREQUENCY_MODE=" + mode, "SSP_MARIADB_TEST_DSN=" + os.Getenv("SSP_MARIADB_TEST_DSN"), "GORACE=atexit_sleep_ms=0"}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	enc := json.NewEncoder(in)
	dec := json.NewDecoder(io.LimitReader(out, 8192))
	a := signedAuthority{request: r}
	if enc.Encode(route) != nil || dec.Decode(&a.key) != nil || dec.Decode(&a.scope) != nil || a.scope.Route != route {
		t.Fatal("pin registration")
	}
	if enc.Encode(true) != nil || in.Close() != nil || dec.Decode(&a.packet) != nil {
		t.Fatal("missing terminal")
	}
	if _, err = io.Copy(io.Discard, out); err != nil {
		t.Fatal(err)
	}
	return a
}
func TestPairedSettlement(t *testing.T) {
	for _, mode := range []string{"accepted", "absent", "short"} {
		t.Run(mode, func(t *testing.T) {
			db := liveDB(t)
			r := seed(t, db, 38)
			ctx := t.Context()
			v := permitFixture(t, db, r)
			hold, err := v.reserve(ctx, db, r, r.Earliest)
			if err != nil {
				t.Fatal(err)
			}
			route := p.Route{Issuer: p.ID{1}, Seat: p.ID{2}, Tenant: r.Tenant, Opportunity: r.Opportunity, Auction: r.Auction, Imp: r.Imp, Bid: r.Bid.Bid, Hold: hold, Generation: r.Generation, Policy: r.PolicyVersion, Latest: r.Earliest.UnixNano(), Upper: r.Deadline.Add(r.Skew).UnixNano()}
			a := pairIssuer(t, r, route, mode)
			// Close after SSP terminal but before DSP settlement.
			execLive(t, db, closeSQL, fmt.Sprintf("%x", r.Tenant), fmt.Sprintf("%x", v.ticket))
			permitRow(t, db, r, v, true, true)
			f, ok := p.Verify(a.key, a.scope, a.packet)
			if !ok {
				t.Fatal("invalid signature")
			}
			s := settler{db, a}
			id := ID(f.Event)
			rejectInvalid(t, s, a, r, id)
			out, err := s.consume(ctx, r, id)
			if mode == "short" {
				if err == nil {
					t.Fatal("short token released skew")
				}
				var phase string
				if e := db.QueryRowContext(ctx, "SELECT phase FROM fc_hold WHERE tenant=?", r.Tenant[:]).Scan(&phase); e != nil || phase != "held" {
					t.Fatal(phase, e)
				}
				countRows(t, db, r, 1, 6)
				assertWindows(t, db, r, 0, 0)
				return
			}
			want, n := "released", 0
			if mode == "accepted" {
				want, n = "committed", 3
			}
			if err != nil || out.Phase != want {
				t.Fatal(out, err)
			}
			if again, e := (settler{liveDB(t), a}).consume(ctx, r, id); e != nil || again != out {
				t.Fatal(again, e)
			}
			countRows(t, db, r, 1, 6)
			assertWindows(t, db, r, n, 0)
		})
	}
}

func rejectInvalid(t *testing.T, s settler, a signedAuthority, r Request, id ID) {
	t.Helper()
	ctx, db := t.Context(), s.db
	var err error
	if _, err = s.consume(ctx, r, ID{99}); err == nil {
		t.Fatal("wrong event")
	}
	bad := a
	bad.scope.Seat[0]++
	if _, err = (settler{db, bad}).consume(ctx, r, id); err == nil {
		t.Fatal("wrong seat")
	}
	bad = a
	bad.request.PolicyVersion++
	if _, err = (settler{db, bad}).consume(ctx, r, id); err == nil {
		t.Fatal("old policy")
	}
}
