//go:build draftlive && draftbrowser

package control

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestDelegatedBrowser(t *testing.T) {
	d := openDelegation(t)
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("SYNTHETIC_CONSOLE_TEST"), "-test.run=^TestDraftBrowser$")
	cmd.Dir = "../../../../console"
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	send := json.NewEncoder(in)
	if err := send.Encode([]string{d.server.URL, ctlItem, d.owner, d.agent, d.finance}); err != nil {
		t.Fatal(err)
	}
	var revoke bool
	if err := json.NewDecoder(out).Decode(&revoke); err != nil || !revoke {
		t.Fatal("browser did not reach revoke", err)
	}
	d.vote(t, true)
	if err := send.Encode(true); err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(os.Stdout, out); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	d.verify(t)
}
