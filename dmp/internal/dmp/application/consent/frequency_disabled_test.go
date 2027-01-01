//go:build consentlive && !frequencylive

package consent

import (
	"errors"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

func TestFrequencyDisabled(t *testing.T) {
	for _, exclusive := range []bool{false, true} {
		end, e := grantEnd(t.Context(), nil, identity.ConsentScope{Purpose: "frequency"}, exclusive)
		if !errors.Is(e, ErrDenied) || !end.IsZero() {
			t.Fatal("frequency enabled without explicit tag")
		}
	}
}
