//go:build !consentlive || !reportlive

package identity_test

import "testing"

func TestNoExportSignature(t *testing.T) {
	d := exampleDecision(t)
	d.Purpose, d.Provider, d.Region, d.Recipient = "export", "synthetic", "test", "local-export-preflight"
	if d.SigningInput() != nil {
		t.Fatal("export enabled without both isolated tags")
	}
}
