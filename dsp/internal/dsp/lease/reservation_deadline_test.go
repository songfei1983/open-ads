package lease

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

// Model a command that only reaches the server after the bid deadline.
// A client-side timeout cannot retract an EVAL already written to the socket.
func TestReserveScriptDeadline(t *testing.T) {
	address := os.Getenv("DSP_VALKEY_TEST_ADDR")
	if address == "" {
		t.Skip("DSP_VALKEY_TEST_ADDR is not set")
	}
	client := &valkey.Client{Address: address, Username: os.Getenv("DSP_VALKEY_TEST_USER"), Password: os.Getenv("DSP_VALKEY_TEST_PASSWORD")}
	defer client.Close()
	ctx := t.Context()
	a, err := NewValkeyBudgetAllocator(client, fmt.Sprint(time.Now().UnixNano()), "test")
	if err != nil {
		t.Fatal(err)
	}
	grant := LeaseGrant{ScopeID: "daily", LeaseID: "test-lease", Available: 100, ExpiresAt: time.Now().Add(time.Minute)}
	if err := a.Install(ctx, grant); err != nil {
		t.Fatal(err)
	}
	key := a.leaseKey(grant.ScopeID, grant.LeaseID)
	id := a.reservationKey("test")
	eval := func(deadline string) (any, error) {
		return client.Do(ctx, "EVAL", reserveBudgetScript, "2", id, key, "fp", deadline, "1", "7", `{"fingerprint":"fp"}`, "30000")
	}
	if _, err := eval("1"); err == nil || !strings.Contains(err.Error(), "BID_DEADLINE_EXCEEDED") {
		t.Fatalf("stale reserve returned %v", err)
	}
	if v, err := client.Do(ctx, "GET", id); err != nil || v != nil {
		t.Fatalf("unexpected reservation %v: %v", v, err)
	}
	for field, want := range map[string]string{"available_micros": "100", "held_micros": "0"} {
		if v, err := client.Do(ctx, "HGET", key, field); err != nil || v != want {
			t.Fatalf("%s=%v: %v", field, v, err)
		}
	}
	first, err := eval(strconv.FormatInt(time.Now().Add(time.Minute).UnixMilli(), 10))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := eval("1"); err != nil || again != first {
		t.Fatalf("committed replay lost: %v", err)
	}
	if v, err := client.Do(ctx, "HGET", key, "held_micros"); err != nil || v != "7" {
		t.Fatalf("incorrect hold %v: %v", v, err)
	}
}
