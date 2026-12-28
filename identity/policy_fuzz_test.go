package identity_test

import (
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

// The shared ingress policy must accept only canonicalizable SHA-256 digests,
// including when untrusted identifiers contain invalid UTF-8 or separators.
func FuzzPolicyValidate(f *testing.F) {
	for _, seed := range []string{"", strings.Repeat("ab", 32), " \t" + strings.Repeat("AB", 32) + "\n", "person@example.com", "+81 (90) 1234-5678", "550e8400-e29b-41d4-a716-446655440000", "\xff\x00"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			t.Skip()
		}
		canonical := identity.Normalize(input)
		if identity.Normalize(canonical) != canonical {
			t.Fatal("normalization is not idempotent")
		}
		decoded, decodeErr := hex.DecodeString(canonical)
		wantAccepted := decodeErr == nil && len(decoded) == 32
		err := identity.Default().Validate(input)
		if (err == nil) != wantAccepted {
			t.Fatalf("acceptance does not match the 32-byte hex digest policy: %q: %v", input, err)
		}
		if err == nil {
			if identity.Classify(input) != "" {
				t.Fatal("accepted token has a rejection classification")
			}
			return
		}
		checkRejection(t, input, err)
	})
}

func checkRejection(t *testing.T, input string, err error) {
	t.Helper()
	kind, ok := identity.KindOf(err)
	if !errors.Is(err, identity.ErrInvalidToken) || !ok || kind != identity.Classify(input) {
		t.Fatalf("rejection lost its typed error or classification: %v", err)
	}
	raw := kind == identity.KindEmail || kind == identity.KindPhone || kind == identity.KindUUID || kind == identity.KindDeviceID || kind == identity.KindEmpty
	if errors.Is(err, identity.ErrRawIdentity) != raw {
		t.Fatal("raw identity rejection lost its privacy classification")
	}
}
