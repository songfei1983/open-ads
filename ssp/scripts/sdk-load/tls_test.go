package main

import (
	"strings"
	"testing"
)

func TestMTLSLoadTargetsRemainLoopback(t *testing.T) {
	t.Setenv("OPENADS_TLS_CA_FILE", "private-ca.pem")
	for _, kind := range []string{"sdk", "impression", "bid", "resolve"} {
		target, err := caseURL(kind, nil)
		if err != nil || !strings.HasPrefix(target, "https://127.0.0.1:") {
			t.Fatalf("TLS target %s: %s %v", kind, target, err)
		}
	}
}

func TestAlternateSharedSSPPort(t *testing.T) {
	t.Setenv("OPENADS_TLS_CA_FILE", "test-ca")
	t.Setenv("OPENADS_SDK_LOAD_ALT_PORTS", "1")
	for _, kind := range []string{"sdk", "impression"} {
		target, err := caseURL(kind, nil)
		if err != nil || !strings.HasPrefix(target, "https://127.0.0.1:28080/") {
			t.Fatal(target, err)
		}
	}
	t.Setenv("OPENADS_SDK_LOAD_ALT_PORTS", "0")
	if loadBaseURL("8080") != "https://127.0.0.1:8080" {
		t.Fatal("default port changed")
	}
}
