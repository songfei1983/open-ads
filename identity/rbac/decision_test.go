package rbac

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"github.com/google/uuid"
	"strings"
	"testing"
)

type decisionDB struct {
	*voteDB
	input            Decision
	actor, member    ID
	reviewer         []byte
	missing, expired bool
}

func (d *decisionDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *decisionDB) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.HasPrefix(q, "SELECT organization_id,subject_version") {
		if d.missing {
			return &emptyReceipt{}, nil
		}
		return &voteRows{[]driver.Value{d.input.Organization[:], int64(d.input.Version), d.input.Digest[:], d.actor[:], d.member[:], d.reviewer, !d.expired}}, nil
	}
	return d.voteDB.QueryContext(ctx, q, args)
}

func TestDecisionPolicy(t *testing.T) {
	s := sessionForTest()
	s.Grants = []Binding{{"finance", "organization", s.Subject.Organization}}
	b := s
	b.Subject.Actor = ID{7}
	b.Subject.Membership = ID{8}
	svc := b
	svc.Subject.Service = true
	aKey, bKey, svcKey := uuid.NewString(), uuid.NewString(), uuid.NewString()
	in := Decision{ID: ID{1}, Organization: s.Subject.Organization, Version: 1, Digest: [32]byte{1}}
	d := &decisionDB{voteDB: &voteDB{}, input: in, actor: s.Subject.Actor, member: s.Subject.Membership, missing: true}
	db := sql.OpenDB(d)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	store, err := NewSyntheticDecisions(db, map[string]Session{aKey: s, bKey: b, svcKey: svc})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	check := func(got, want error) {
		t.Helper()
		if !errors.Is(got, want) {
			t.Fatal(got, want)
		}
	}
	check(store.Propose(ctx, "", in), ErrUnauthenticated)
	check(store.Propose(ctx, svcKey, in), ErrHidden)
	check(store.Approve(ctx, bKey, in), ErrHidden)
	check(store.Propose(ctx, aKey, in), nil)
	d.missing = false
	check(store.Propose(ctx, aKey, in), nil)
	check(store.Propose(ctx, bKey, in), ErrHidden)
	check(store.Approve(ctx, aKey, in), ErrHidden)
	d.expired = true
	check(store.Approve(ctx, bKey, in), ErrHidden)
	d.expired = false
	altered := in
	altered.Version++
	check(store.Approve(ctx, bKey, altered), ErrHidden)
	for _, fail := range []string{"UPDATE payment_decision", "INSERT INTO audit_event", "SELECT epoch", "SELECT 1"} {
		d.fail = fail
		check(store.Approve(ctx, bKey, in), ErrUnavailable)
	}
	d.fail = ""
	check(store.Approve(ctx, bKey, in), nil)
	d.reviewer = b.Subject.Actor[:]
	check(store.Approve(ctx, bKey, in), nil)
	d.reviewer = []byte("other")
	check(store.Approve(ctx, bKey, in), ErrHidden)
}
