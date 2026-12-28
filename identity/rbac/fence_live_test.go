//go:build rbaclive && fencecheck

package rbac

import (
	"context"
	"database/sql"
	"errors"
	"github.com/google/uuid"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func liveFence(t *testing.T) *Fence {
	iam, _ := liveDB(t)
	t.Setenv("RBAC_LIVE_ADDR", os.Getenv("RBAC_SUPPLY_ADDR"))
	supply, _ := liveDB(t)
	t.Setenv("RBAC_LIVE_ADDR", os.Getenv("RBAC_DEMAND_ADDR"))
	demand, _ := liveDB(t)
	f, err := NewFence(iam, supply, demand)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func execute(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func probeWrite(t *testing.T, f *Fence, p Principal, allowed bool) {
	t.Helper()
	for _, target := range []string{"supply", "demand"} {
		called := false
		err := f.WithWrite(t.Context(), target, p, func(tx *sql.Tx, id ID) error {
			called = true
			_, err := tx.ExecContext(t.Context(), "INSERT INTO writes VALUES (?,?)", id[:], p.Epoch)
			return err
		})
		if called != allowed || (err == nil) != allowed {
			t.Fatalf("%s allowed=%t called=%t err=%v", target, allowed, called, err)
		}
	}
}

func TestFenceBeforeRestart(t *testing.T) {
	f := liveFence(t)
	a := sessionForTest().Subject
	b := a
	b.Tenant = ID{9}
	seedTargets(t, f, a, b)
	// Hold a real target transaction while authority advances. The second target
	// times out after the first target has durably acknowledged the new epoch.
	entered, done, drain := make(chan struct{}), make(chan error, 1), make(chan struct{})
	go func() {
		done <- f.WithWrite(t.Context(), "demand", a, func(tx *sql.Tx, id ID) error {
			close(entered)
			select {
			case <-drain:
			case <-t.Context().Done():
				return t.Context().Err()
			}
			_, err := tx.ExecContext(t.Context(), "INSERT INTO writes VALUES (?,2)", id[:])
			return err
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("admission timeout")
	}
	execute(t, f.identity, "UPDATE tenant SET epoch=3 WHERE tenant_id=?", a.Tenant[:])
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := f.Recover(ctx, a.Tenant)
	close(drain)
	if err == nil || !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("expected lock timeout")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	probeWrite(t, f, a, false)
	a.Epoch = 3
	probeWrite(t, f, a, false)
	probeWrite(t, f, b, true)
	// Cancellation may have lost a successful reply. Reconcile without guessing.
	if err := f.Recover(t.Context(), a.Tenant); err != nil {
		t.Fatal(err)
	}
	probeWrite(t, f, a, true)
	execute(t, f.identity, "UPDATE tenant SET epoch=4 WHERE tenant_id=?", a.Tenant[:])
	execute(t, f.demand, "CREATE TRIGGER reject_fence BEFORE UPDATE ON tenant_fence FOR EACH ROW SIGNAL SQLSTATE '45000'")
	if f.Recover(t.Context(), a.Tenant) == nil {
		t.Fatal("partial failure")
	}
	probeWrite(t, f, a, false)
	a.Epoch = 4
	probeWrite(t, f, a, false)
}

func TestFenceAfterRestart(t *testing.T) {
	f := liveFence(t)
	p := sessionForTest().Subject
	for db, want := range map[*sql.DB]int{f.supply: 4, f.demand: 3} {
		var saved int
		if err := db.QueryRowContext(t.Context(), "SELECT epoch FROM tenant_fence WHERE tenant_id=?", p.Tenant[:]).Scan(&saved); err != nil || saved != want {
			t.Fatalf("partial acknowledgement %d %v", saved, err)
		}
	}
	probeWrite(t, f, p, false)
	p.Epoch = 3
	probeWrite(t, f, p, false)
	execute(t, f.demand, "DROP TRIGGER reject_fence")
	fresh := p
	fresh.Epoch = 4
	probeWrite(t, f, fresh, false)
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	probeWrite(t, f, p, false)
	probeWrite(t, f, fresh, true)
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	execute(t, f.identity, "UPDATE tenant SET epoch=5 WHERE tenant_id=?", p.Tenant[:])
	execute(t, f.demand, "DELETE FROM tenant_fence WHERE tenant_id=?", p.Tenant[:])
	if err := f.Recover(t.Context(), p.Tenant); err == nil {
		t.Fatal("missing target")
	}
	fresh.Epoch = 5
	probeWrite(t, f, fresh, false)
}

func seedTargets(t *testing.T, f *Fence, a, b Principal) {
	for name, db := range map[string]*sql.DB{"supply": f.supply, "demand": f.demand} {
		execute(t, db, "CREATE TABLE writes(tenant_id BINARY(16),epoch BIGINT) ENGINE=InnoDB")
		for _, p := range []Principal{a, b} {
			execute(t, db, "INSERT INTO tenant_fence VALUES (?,?,2)", p.Tenant[:], name)
		}
	}
	for _, p := range []Principal{a, b} {
		execute(t, f.identity, "INSERT INTO tenant VALUES (?,2)", p.Tenant[:])
		probeWrite(t, f, p, false)
		if err := f.Recover(t.Context(), p.Tenant); err != nil {
			t.Fatal(err)
		}
		probeWrite(t, f, p, true)
	}
}

func TestFenceHTTP(t *testing.T) {
	f := liveFence(t)
	run := func(q string, args ...any) { execute(t, f.identity, q, args...) }
	p, creds, keys := seedRevocation(t, run, ID{20})
	execute(t, f.supply, "INSERT INTO tenant_fence VALUES (?,'supply',2)", p.Tenant[:])
	execute(t, f.demand, "INSERT INTO tenant_fence VALUES (?,'demand',2)", p.Tenant[:])
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	h, err := f.NewFencedHandler(creds)
	if err != nil {
		t.Fatal(err)
	}
	vote := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), "DELETE", "/admin/v2/role-bindings/"+uuid.UUID(p.Actor).String(), nil)
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("If-Match", `"1"`)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if vote(keys[0]).Code != 202 {
		t.Fatal("proposal")
	}
	execute(t, f.demand, "CREATE TRIGGER block_target BEFORE UPDATE ON tenant_fence FOR EACH ROW SIGNAL SQLSTATE '45000'")
	w := vote(keys[1])
	if w.Code != 503 || !strings.Contains(w.Body.String(), "revocation_committed_fence_pending") {
		t.Fatal(w.Code, w.Body.String())
	}
	verifyRevocation(t, f.identity, p, 3, 2)
	probeWrite(t, f, p, false)
	p.Epoch = 3
	probeWrite(t, f, p, false)
	execute(t, f.demand, "DROP TRIGGER block_target")
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	// Probe only checks epoch admission. The revoked actor must not be reused.
	p.Actor, p.Membership = ID{1}, ID{1}
	probeWrite(t, f, p, true)
	if vote(keys[1]).Code != 404 {
		t.Fatal("old session")
	}
}

func TestFenceRemove(t *testing.T) {
	f := liveFence(t)
	run := func(q string, args ...any) { execute(t, f.identity, q, args...) }
	p, creds, keys := seedRevocation(t, run, ID{93})
	execute(t, f.supply, "INSERT INTO tenant_fence VALUES (?,'supply',2)", p.Tenant[:])
	execute(t, f.demand, "INSERT INTO tenant_fence VALUES (?,'demand',2)", p.Tenant[:])
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	h, err := f.NewFencedHandler(creds)
	if err != nil {
		t.Fatal(err)
	}
	leaf := uuid.New()
	run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'leaf','agency')", p.Tenant[:], leaf[:])
	execute(t, f.demand, "CREATE TRIGGER reject_remove BEFORE UPDATE ON tenant_fence FOR EACH ROW SIGNAL SQLSTATE '45000'")
	w := removeHTTP(t.Context(), h, keys[0], "organizations/"+leaf.String(), `"1"`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "revocation_committed_fence_pending") {
		t.Fatal(w.Code, w.Body.String())
	}
	probeWrite(t, f, p, false)
	p.Epoch = 3
	probeWrite(t, f, p, false)
	execute(t, f.demand, "DROP TRIGGER reject_remove")
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	probeWrite(t, f, p, true)
	var version int
	if err := f.identity.QueryRowContext(t.Context(), "SELECT version FROM organization WHERE tenant_id=? AND id=? AND revoked_at IS NOT NULL", p.Tenant[:], leaf[:]).Scan(&version); err != nil || version != 2 {
		t.Fatal(err, version)
	}
}
