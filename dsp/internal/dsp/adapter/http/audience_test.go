package http

import (
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/identity/audience"
	"strings"
	"testing"
	"time"
)

func TestSignedSegments(t *testing.T) {
	cfg := &config.Config{AudienceKey: strings.Repeat("k", 32), AdminTenantID: strings.Repeat("a", 32)}
	user := []byte(`{"data":[{"id":"openads-dmp","segment":[{"id":"demo-readers"}]}]}`)
	body := []byte(`{"user":` + string(user) + "}")
	for _, tc := range []struct {
		tenant string
		body   []byte
		delta  time.Duration
		want   bool
	}{
		{cfg.AdminTenantID, body, 0, true}, {"other", body, 0, false}, {cfg.AdminTenantID, []byte("altered"), 0, false}, {cfg.AdminTenantID, body, -time.Minute, false},
	} {
		sig := audience.Sign(cfg.AudienceKey, tc.tenant, tc.body, time.Now().Add(tc.delta))
		if trustedSegments(cfg, body, user, sig)["demo-readers"] != tc.want {
			t.Fatal(tc)
		}
	}
	if trustedSegments(cfg, body, user, "") != nil {
		t.Fatal("unsigned segments accepted")
	}
}
