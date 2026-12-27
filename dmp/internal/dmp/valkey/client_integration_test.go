//go:build integration

package valkey

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCommandContract(t *testing.T) {
	ctx := t.Context()
	c := authenticatedClient(t)

	defer func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	}()
	check := func(want any, args ...string) {
		t.Helper()
		got, err := c.Do(ctx, args...)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %#v, want %#v: %v", args[0], got, want, err)
		}
	}
	key := fmt.Sprintf("dmp:contract:{%d}", time.Now().UnixNano())
	check(nil, "GET", key)
	check("OK", "SET", key, "", "NX", "EX", "60")
	check(nil, "SET", key, "replacement", "NX", "EX", "60")
	check([]any{"", nil}, "MGET", key, key+":missing")
	if _, err := c.Do(ctx, "GET", "other:contract"); err == nil || !strings.Contains(err.Error(), "NOPERM") {
		t.Fatalf("ACL: %v", err)
	}
	check("", "GET", key)
	check([]any{"", int64(1)}, "EVAL", "return {redis.call('GET',KEYS[1]),1}", "1", key)
	first, err := c.Do(ctx, "CLIENT", "ID")
	if err != nil {
		t.Fatal(err)
	}
	check(first, "CLIENT", "ID")
	check("OK", "QUIT")
	if _, err := c.Do(ctx, "GET", key); err == nil {
		t.Fatal("expected stale connection error")
	}
	check("", "GET", key)
	if next, err := c.Do(ctx, "CLIENT", "ID"); err != nil || next == first {
		t.Fatalf("failed to reconnect: %v %v", next, err)
	}
	checkConcurrent(t, c, key)
	check(int64(1), "DEL", key)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Do(ctx, "PING"); err == nil {
		t.Fatal("accepted command after Close")
	}
}

func authenticatedClient(t *testing.T) *Client {
	t.Helper()
	addr := os.Getenv("DMP_VALKEY_TEST_ADDR")
	if addr == "" {
		t.Skip("DMP_VALKEY_TEST_ADDR is not set")
	}
	user, pass := os.Getenv("DMP_VALKEY_TEST_USER"), os.Getenv("DMP_VALKEY_TEST_PASSWORD")
	if user == "" {
		user = "dmp"
	}
	if pass == "" {
		pass = "dmp_valkey_password"
	}
	ctx := t.Context()
	bad := &Client{Address: addr, Username: user, Password: pass + "-invalid"}
	if _, err := bad.Do(ctx, "PING"); err == nil || !strings.Contains(err.Error(), "authenticate") {
		t.Fatalf("bad auth: %v", err)
	}
	return &Client{Address: addr, Username: user, Password: pass}
}

func checkConcurrent(t *testing.T, c *Client, key string) {
	ctx := t.Context()
	t.Run("concurrent", func(t *testing.T) {
		for i := range 12 {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				k := fmt.Sprintf("%s:%d", key, i)
				if got, err := c.Do(ctx, "SET", k, k, "EX", "60"); err != nil || got != "OK" {
					t.Fatalf("SET: %v %v", got, err)
				}
				if got, err := c.Do(ctx, "GET", k); err != nil || got != k {
					t.Fatalf("GET: %v %v", got, err)
				}
			})
		}
	})
}
