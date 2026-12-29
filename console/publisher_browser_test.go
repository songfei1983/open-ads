//go:build consolelive && (publisherbrowser || draftbrowser)

package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"github.com/songfei1983/open-ads/identity/rbac"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestPublisherBrowser(t *testing.T) {
	var cfg [5]string
	if err := json.NewDecoder(os.Stdin).Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(cfg[0])
	if err != nil || target.Hostname() != "127.0.0.1" || target.Scheme != "http" {
		t.Fatal("loopback required")
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{DisableKeepAlives: true}
	var pub, id rbac.ID
	for key, dst := range map[string][]byte{cfg[1]: pub[:], cfg[2]: id[:]} {
		if n, err := hex.Decode(dst, []byte(key)); err != nil || n != 16 {
			t.Fatal("invalid fixture")
		}
	}
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	end := time.Now().Add(time.Minute)
	h, tickets, err := newPublisherConsole(srv.Listener.Addr().String(), proxy, []publisherSeat{{pub, id, cfg[3], end}, {pub, id, cfg[4], end}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h
	srv.StartTLS()
	pin := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	exerciseBrowser(t, "scripts/publisher-browser.mjs", []string{srv.URL, tickets[0], tickets[1], base64.StdEncoding.EncodeToString(pin[:])}, func() {
		_, run := liveDB(t)
		tenant := rbac.ID{15: 2}
		run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", tenant[:])
	})
}
func exerciseBrowser(t *testing.T, script string, payload []string, checkpoint func()) {
	cmd := exec.CommandContext(t.Context(), "node", script)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.Getenv("TMPDIR")}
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
	if err := send.Encode(payload); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "checkpoint" {
		t.Fatal("browser did not reach checkpoint")
	}
	checkpoint()
	if err := send.Encode(true); err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if !scanner.Scan() || scanner.Text() != "verified" {
		t.Fatal("revocation failed")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
