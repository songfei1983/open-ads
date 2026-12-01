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
