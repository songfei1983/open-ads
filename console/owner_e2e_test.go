//go:build consolelive && ownere2e

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

func ownerUser(tenant, actor byte) rbac.Session {
	p := rbac.Principal{Tenant: rbac.ID{tenant}, Actor: rbac.ID{actor}, Membership: rbac.ID{actor}, Organization: rbac.ID{4}, Kind: "publisher", Epoch: 1}
	return rbac.Session{Subject: p, Grants: []rbac.Binding{{Role: "tenant_admin", Scope: "tenant", Target: p.Tenant}}, Expires: time.Now().Add(time.Minute)}
}

func seedOwners(t *testing.T, f *rbac.Fence, iam, supply, demand func(string, ...any)) {
	for _, tenant := range []byte{1, 2} {
		id, home, owner, binding := rbac.ID{tenant}, rbac.ID{4}, rbac.ID{5}, rbac.ID{12}
		iam("INSERT INTO tenant VALUES (?,1)", id[:])
		iam("INSERT INTO organization(tenant_id,id,name,kind,version) VALUES (?,?,'shared','publisher',?)", id[:], home[:], tenant)
		for _, actor := range []byte{5, 6, 7, 8} {
			a := rbac.ID{actor}
			iam("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], a[:])
			if actor == 8 {
				continue
			}
			iam("INSERT INTO membership(tenant_id,id,principal_id,organization_id,version) VALUES (?,?,?,?,?)", id[:], a[:], a[:], home[:], tenant)
			iam("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'tenant_admin','tenant',?)", id[:], a[:], a[:], id[:])
		}
		iam("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'publisher_operator','publisher',?)", id[:], binding[:], owner[:], home[:])
		supply("INSERT INTO tenant_fence VALUES (?,'supply',1)", id[:])
		demand("INSERT INTO tenant_fence VALUES (?,'demand',1)", id[:])
		if err := f.Recover(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFrozenOwner(t *testing.T) {
	db, iam := liveDB(t)
	s, supply := liveDatabase(t, "RBAC_SUPPLY_ADDR", "ssp_db")
	d, demand := liveDatabase(t, "RBAC_DEMAND_ADDR", "dsp_db")
	f, err := rbac.NewFence(db, s, d)
	if err != nil {
		t.Fatal(err)
	}
	seedOwners(t, f, iam, supply, demand)
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	users := []rbac.Session{ownerUser(1, 5), ownerUser(2, 5), ownerUser(1, 6), ownerUser(1, 7)}
	h, keys, err := newOwnerConsole(srv.Listener.Addr().String(), f, users)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h
	srv.StartTLS()
	pin := sha256.Sum256(srv.Certificate().RawSubjectPublicKeyInfo)
	payload, err := json.Marshal(append([]string{srv.URL, base64.StdEncoding.EncodeToString(pin[:])}, keys...))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/owner-browser.mjs")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.Getenv("TMPDIR")}
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil || string(out) != "verified\n" {
		t.Fatal("Chrome failed", err)
	}
	for _, n := range []byte{1, 2} {
		verifyOwner(t, db, s, d, n)
	}
}

func verifyOwner(t *testing.T, db, s, d *sql.DB, n byte) {
	tenant, owner := rbac.ID{n}, rbac.ID{5}
	count := func(conn *sql.DB, want int, q string, args ...any) {
		t.Helper()
		var got int
		err := conn.QueryRowContext(t.Context(), q, append([]any{tenant[:]}, args...)...).Scan(&got)
		if err != nil || got != want {
			t.Fatalf("tenant %d got %d want %d %v %s", n, got, want, err, q)
		}
	}
	epoch, creates, votes := 1, 3, 0
	if n == 1 {
		epoch, creates, votes = 2, 2, 1
	}
	count(db, creates, "SELECT COUNT(*) FROM creation_receipt WHERE tenant_id=?")
	count(db, creates, "SELECT COUNT(*) FROM audit_event WHERE tenant_id=? AND actor_id=? AND outcome='allow' AND change_kind='create'", owner[:])
	count(db, creates, "SELECT COUNT(*) FROM organization WHERE tenant_id=?")
	count(db, 4, "SELECT COUNT(*) FROM membership WHERE tenant_id=?")
	count(db, 0, "SELECT COUNT(*) FROM pending_revocation WHERE tenant_id=?")
	count(db, votes, "SELECT COUNT(*) FROM role_binding WHERE tenant_id=? AND role_name='publisher_operator' AND revoked_at IS NOT NULL AND version=2")
	for i, action := range []string{"binding.revoke.request", "binding.revoke.confirm"} {
		actor, binding := rbac.ID{byte(i + 6)}, rbac.ID{12}
		count(db, votes, "SELECT COUNT(*) FROM audit_event WHERE tenant_id=? AND actor_id=? AND resource_id=? AND action_name=? AND outcome='allow'", actor[:], binding[:], action)
	}
	count(db, 2, "SELECT COUNT(*) FROM audit_event WHERE tenant_id=? AND outcome='deny' AND action_name='GET.denied' AND actor_id=?", owner[:])
	count(db, votes, "SELECT COUNT(*) FROM audit_event WHERE tenant_id=? AND outcome='deny' AND action_name='POST.denied' AND actor_id=?", owner[:])
	count(db, epoch, "SELECT epoch FROM tenant WHERE tenant_id=?")
	count(db, epoch, "SELECT released_epoch FROM fence_release WHERE tenant_id=?")
	for _, target := range []*sql.DB{s, d} {
		count(target, epoch, "SELECT epoch FROM tenant_fence WHERE tenant_id=?")
	}
}
