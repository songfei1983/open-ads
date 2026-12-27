package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

func TestDecodeInstances(t *testing.T) {
	rows := []any{`{"instance_id":"ignored","manifest_version":"v2","observed_version":"v1","ready":true,"heartbeat_unix":70}`, `{"ready":true,"heartbeat_unix":69}`, `{"ready":false,"heartbeat_unix":100}`, nil, "", "{", int64(1)}
	got := decodeInstances([]string{"z", "b", "c", "d", "e", "f", "g", "a"}, rows, time.Unix(100, 0))
	if len(got) != 8 {
		t.Fatal(got)
	}
	for i, id := range []string{"a", "b", "c", "d", "e", "f", "g", "z"} {
		v := got[i]
		if v.InstanceID != id || v.Stale != (id != "z") || v.Ready != (id == "z" || id == "b") {
			t.Errorf("%s: %+v", id, v)
		}
	}
	if v := got[7]; v.ManifestVersion != "v2" || v.ObservedVersion != "v1" || v.HeartbeatUnix != 70 {
		t.Fatal(v)
	}
}

func TestHeartbeatErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := &valkey.Client{Address: "127.0.0.1:1"}
	h := Heartbeat{InstanceID: "a"}
	for _, w := range []Writer{{Tenant: "t"}, {Client: c}} {
		if err := w.Report(ctx, h); err == nil || errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	for _, r := range []Reader{{Tenant: "t"}, {Client: c}} {
		if _, err := r.Instances(ctx); err == nil || errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
	w := Writer{c, "t"}
	if err := w.Report(ctx, Heartbeat{}); err == nil || errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := w.Report(ctx, h); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r := Reader{c, "t"}
	if _, err := r.Instances(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
