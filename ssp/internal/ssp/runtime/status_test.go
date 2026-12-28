package runtime

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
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

func TestHeartbeatCommands(t *testing.T) {
	w := Writer{Tenant: "t"}
	h := Heartbeat{InstanceID: "z", Ready: true, HeartbeatUnix: time.Now().Unix()}

	for _, fail := range []string{"SET", "ZADD", "ZREMRANGEBYSCORE", ""} {
		var commands []string
		err := w.report(t.Context(), h, func(ctx context.Context, a ...string) (any, error) {
			commands = append(commands, a[0])
			checkCommand(t, a, h)
			if a[0] == fail {
				return nil, context.Canceled
			}
			return nil, nil
		})
		want := []string{"SET", "ZADD", "ZREMRANGEBYSCORE"}
		switch fail {
		case "SET":
			want = want[:1]
		case "ZADD":
			want = want[:2]
		}
		if !slices.Equal(commands, want) || (len(want) < 3 && !errors.Is(err, context.Canceled)) || (len(want) == 3 && err != nil) {
			t.Fatal(commands, err)
		}
	}
}
func TestReadCommands(t *testing.T) {
	payload := fmt.Sprintf(`{"ready":true,"heartbeat_unix":%d}`, time.Now().Unix())
	r := Reader{Tenant: "t"}
	for _, fail := range []bool{true, false} {
		rows, err := r.instances(t.Context(), func(ctx context.Context, a ...string) (any, error) {
			if slices.Equal(a, []string{"ZRANGEBYSCORE", "ssp:runtime-index:{t}", "-inf", "+inf"}) {
				return []any{"z", nil, "", "a"}, nil
			}
			if !slices.Equal(a, []string{"MGET", "ssp:runtime:{t}:z", "ssp:runtime:{t}:a"}) {
				t.Fatal(a)
			}
			if fail {
				return nil, context.Canceled
			}
			return []any{payload}, nil
		})
		if fail {
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || len(rows) != 2 || rows[0].InstanceID != "a" || !rows[0].Stale || rows[1].InstanceID != "z" || rows[1].Stale {
			t.Fatal(rows, err)
		}
	}
}
func TestEmptyIndex(t *testing.T) {
	r := Reader{Tenant: "t"}
	for _, ids := range [][]any{nil, {"", nil}} {
		rows, err := r.instances(t.Context(), func(_ context.Context, a ...string) (any, error) {
			if a[0] != "ZRANGEBYSCORE" {
				t.Fatal(a)
			}
			return ids, nil
		})
		if err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	}
}
func checkCommand(t *testing.T, a []string, h Heartbeat) {
	t.Helper()
	switch a[0] {
	case "SET":
		if a[1] != "ssp:runtime:{t}:z" || a[3] != "EX" || a[4] != "30" {
			t.Fatal(a)
		}

	case "ZADD":
		if a[1] != "ssp:runtime-index:{t}" || a[2] != strconv.FormatInt(h.HeartbeatUnix, 10) || a[3] != "z" {
			t.Fatal(a)
		}
	case "ZREMRANGEBYSCORE":
		cutoff, e := strconv.ParseInt(a[3], 10, 64)
		if e != nil || a[1] != "ssp:runtime-index:{t}" || a[2] != "-inf" || cutoff < h.HeartbeatUnix-60 || cutoff > time.Now().Unix()-60 {
			t.Fatal(a)
		}
	}
}
