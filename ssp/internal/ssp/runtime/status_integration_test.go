//go:build integration

package runtime

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

func TestHeartbeatContract(t *testing.T) {
	addr := os.Getenv("SSP_VALKEY_TEST_ADDR")
	if addr == "" {
		t.Skip("SSP_VALKEY_TEST_ADDR is not set")
	}
	c := &valkey.Client{Address: addr, Username: os.Getenv("SSP_VALKEY_TEST_USER"), Password: os.Getenv("SSP_VALKEY_TEST_PASSWORD")}
	ctx := t.Context()
	cmd := func(args ...string) any {
		t.Helper()
		v, err := c.Do(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	tenant := fmt.Sprintf("contract-%d", time.Now().UnixNano())
	index := "ssp:runtime-index:{" + tenant + "}"
	defer cmd("DEL", index, "ssp:runtime-index:{"+tenant+"-other}")
	w, r := Writer{c, tenant}, Reader{c, tenant}
	now := time.Now().Unix()
	h := Heartbeat{InstanceID: "a", Ready: true, ManifestVersion: "v2", ObservedVersion: "v1", HeartbeatUnix: now}
	checkIndexFailures(t, w, r, h, index, cmd)
	cmd("ZADD", index, "1", "expired", fmt.Sprint(now), "", fmt.Sprint(now), "missing")
	other := Writer{c, tenant + "-other"}
	if err := other.Report(ctx, h); err != nil {
		t.Fatal(err)
	}
	t.Run("publish", func(t *testing.T) {
		for _, id := range []string{"b", "a"} {
			t.Run(id, func(t *testing.T) {
				t.Parallel()
				v := h
				v.InstanceID = id
				v.ManifestVersion = id
				if err := w.Report(ctx, v); err != nil {
					t.Fatal(err)
				}
			})
		}
	})
	if ttl := cmd("TTL", "ssp:runtime:{"+tenant+"}:a").(int64); ttl <= 0 || ttl > 30 {
		t.Fatal(ttl)
	}
	cmd("DEL", w.key("b"))
	checkTenants(t, r, other.Tenant)
}
func checkTenants(t *testing.T, r Reader, otherTenant string) {
	ctx := t.Context()
	rows, err := r.Instances(ctx)
	if err != nil || len(rows) != 3 || rows[0].InstanceID != "a" || rows[0].ManifestVersion != "a" || rows[0].Stale || rows[1].InstanceID != "b" || !rows[1].Stale || rows[2].InstanceID != "missing" || !rows[2].Stale {
		t.Fatalf("%+v %v", rows, err)
	}
	r.Tenant = otherTenant
	if rows, err := r.Instances(ctx); err != nil || len(rows) != 1 || rows[0].ManifestVersion != "v2" {
		t.Fatalf("%+v %v", rows, err)
	}
}

func checkIndexFailures(t *testing.T, w Writer, r Reader, h Heartbeat, index string, cmd func(...string) any) {
	ctx := t.Context()
	empty := func() {
		t.Helper()
		if rows, err := r.Instances(ctx); err != nil || rows == nil || len(rows) != 0 {
			t.Fatalf("expected empty: %v %v", rows, err)
		}
	}
	empty()

	cmd("ZADD", index, "1", "")
	empty()
	cmd("SET", index, "wrong-type", "EX", "60")
	if err := w.Report(ctx, h); err == nil || !strings.Contains(err.Error(), "index SSP heartbeat") {
		t.Fatal(err)
	}
	if _, err := r.Instances(ctx); err == nil || !strings.Contains(err.Error(), "WRONGTYPE") {
		t.Fatal(err)
	}
	cmd("DEL", index)
}
