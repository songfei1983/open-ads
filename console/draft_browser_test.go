//go:build consolelive && draftbrowser

package main

import (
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
	"testing"
	"time"
)

func TestDraftBrowser(t *testing.T) {
	var cfg [6]string
	input := json.NewDecoder(os.Stdin)
	if err := input.Decode(&cfg); err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse(cfg[0])
	if err != nil || target.Hostname() != "127.0.0.1" || target.Scheme != "http" {
		t.Fatal("loopback required")
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{DisableKeepAlives: true}
	var adv rbac.ID
	if n, err := hex.Decode(adv[:], []byte(cfg[1])); err != nil || n != 16 {
		t.Fatal("invalid advertiser")
	}
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	end := time.Now().Add(time.Minute)
	h, tickets, err := draftWorkspace(srv.Listener.Addr().String(), proxy, []draftSeat{{adv, "advertiser_operator", cfg[2], end}, {adv, "agency_operator", cfg[3], end}, {adv, "finance", cfg[4], end}}, cfg[5] != "")
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h
	srv.StartTLS()
	pin := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	exerciseBrowser(t, "scripts/draft-browser.mjs", []string{srv.URL, tickets[0], tickets[1], tickets[2], base64.StdEncoding.EncodeToString(pin[:]), cfg[5]}, func() {
		if err := json.NewEncoder(os.Stdout).Encode(true); err != nil {
			t.Fatal(err)
		}
		var done bool
		if err := input.Decode(&done); err != nil || !done {
			t.Fatal("checkpoint failed")
		}
	})
}
