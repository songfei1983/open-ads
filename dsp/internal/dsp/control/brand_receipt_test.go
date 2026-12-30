//go:build draftlive && inventorylive && consentlive && qualitylive

package control

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/consenttest"
)

func paidReceipt(t *testing.T, p DeliveryPlan, f identity.BrandFrame) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("PAID_AUTHORITY"), "-test.run=^TestPaidBrandAuthority$")
	for _, name := range []string{"CONSENT_SQL", "CONSENT_PASSWORD", "CONSENT_CACHE", "DSP_SQL", "DSP_PASSWORD", "DSP_INBOX_BIN"} {
		cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			if err := cmd.Wait(); err != nil {
				t.Log("authority stopped", err)
			}
		}
	}()
	in, out := json.NewDecoder(io.LimitReader(stdout, 8192)), json.NewEncoder(stdin)
	if out.Encode(map[string]any{"Tenant": p.Tenant, "Auction": f.Auction, "Property": f.Property, "Advertiser": p.Advertiser, "Until": f.Until}) != nil {
		t.Fatal("control pipe")
	}
	post := consenttest.BrandPoster(t, in)
	phase := func(name string) {
		var ack string
		if out.Encode(name) != nil || in.Decode(&ack) != nil || ack != name {
			t.Fatal("unexpected phase")
		}
	}
	post(f, 403)
	phase("authorize")
	wrong := f
	wrong.Policy++
	post(wrong, 403)
	wrong = f
	wrong.Tenant[0] ^= 1
	post(wrong, 403)
	post(f, 204)
	post(f, 403)
	phase("withdraw")
	post(f, 403)
	var digest string
	if out.Encode("receipt") != nil || in.Decode(&digest) != nil {
		t.Fatal("missing receipt")
	}
	if _, err := io.Copy(io.Discard, stdout); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	return digest
}
