//go:build frequencylive && consentlive && frequencybridge && budgetpair && !loadpair

package frequency

import (
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"os"
	"testing"
	"time"
)

func selectBatch(t *testing.T, _ [20]*coordinator, _ [20]Request, routes batchRoutes) (decision.Decisioner, func([]time.Duration, []time.Duration, [20][32]byte), [32]byte) {
	if os.Getenv("PAIR_TARGET") != "" {
		t.Fatal("missing paired build")
	}
	return routes, nil, [32]byte{}
}
