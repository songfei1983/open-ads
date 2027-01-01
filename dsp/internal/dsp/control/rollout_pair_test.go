//go:build targetinglive && rolloutpair

package control

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestRolloutHolds(t *testing.T) {
	s, h, line := previewDraft(t)
	path := "line-items/" + line.ID
	ctx := t.Context()
	publishDraft(t, h, path, 1, 202)
	p, e := s.approveSlate(ctx, slateRules(t, s, []LineItem{line}))
	if e != nil {
		t.Fatal(e)
	}
	readyPreview(t, s, p)
	probe := func(mode string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, os.Getenv("ROLLOUT_BIN"), "-test.run=^TestRolloutFrequencyWorker$", "-test.v")
		cmd.Env = []string{"GORACE=atexit_sleep_ms=0", "FC_MODE=" + mode, fmt.Sprintf("FC_TENANT=%x", p.key.Tenant), fmt.Sprintf("FC_LINE=%x", p.lines[0].stamp.Line)}
		for _, key := range []string{"FREQUENCY_DSN", "PAIR_VALKEY", "PAIR_PASSWORD"} {
			cmd.Env = append(cmd.Env, key+"="+os.Getenv(key))
		}
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: TestRolloutFrequencyWorker ") {
			t.Fatal(mode, err, string(out))
		}
		t.Log(mode, string(out))
	}
	probe("fill")
	old := signedPreview(t, s, p, "USD", false)
	old(200, true)
	if e = s.pausePreview(ctx, p); e != nil {
		t.Fatal(e)
	}
	old(403, false)
	probe("paused")
	line.BidCPMMicros++
	adminCall(t, h, "PUT", path, line, 200, &line)
	publishDraft(t, h, path, 2, 202)
	next, err := s.approveSlate(ctx, slateRules(t, s, []LineItem{line}))
	if err != nil || next.key == p.key {
		t.Fatal(err)
	}
	old(403, false)
	signedPreview(t, s, next, "USD", false)(403, false)
	probe("republished")
	readyPreview(t, s, next)
	old(403, false)
	signedPreview(t, s, next, "USD", false)(200, true)
	probe("enabled")
}
