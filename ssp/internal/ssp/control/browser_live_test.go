//go:build inventorylive && publisherbrowser

package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestInventoryBrowser(t *testing.T) {
	a, b := rand.Text()+rand.Text(), rand.Text()+rand.Text()
	p := probeWithCredentials(t, a, b)
	p.seed(t, p.a, "A")
	p.seed(t, p.b, "B")
	payload, err := json.Marshal([]string{p.server.URL, parentID, resourceID, a, b})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("SYNTHETIC_CONSOLE_TEST"), "-test.run=^TestPublisherBrowser$", "-test.v")
	cmd.Dir = "../../../../console"
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	p.assertPublished(t, p.a, 1)
	p.assertPublished(t, p.b, 0)
}
