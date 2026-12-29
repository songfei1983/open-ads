package rbac

import (
	"context"
	"database/sql"
	"errors"
	"github.com/google/uuid"
	"testing"
)

func TestSegmentRelease(t *testing.T) {
	d := &voteDB{}
	db := sql.OpenDB(d)
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	s := sessionForTest()
	key := uuid.NewString()
	admin := s
	admin.Grants = []Binding{{"tenant_admin", "tenant", s.Subject.Tenant}}
	other := uuid.NewString()
	reader, err := NewSyntheticSegmentReader(db, map[string]Session{key: admin, other: s})
	if err != nil {
		t.Fatal(err)
	}
	check := func(token string, fail bool, lookupErr, want error, version uint64) {
		t.Helper()
		got, err := reader.Version(t.Context(), token, func(_ context.Context, id ID) (uint64, error) {
			if id != s.Subject.Tenant || token != key {
				t.Fatal("scope")
			}
			if fail {
				d.fail = "fence_release"
			}
			return 7, lookupErr
		})
		if !errors.Is(err, want) || got != version {
			t.Fatal(got, err)
		}
	}
	check("", false, nil, ErrUnauthenticated, 0)
	check(other, false, nil, ErrHidden, 0)
	check(key, false, nil, nil, 7)
	check(key, false, ErrHidden, ErrHidden, 0)
	check(key, true, nil, ErrUnavailable, 0)
	check(key, false, nil, ErrUnavailable, 0)
	if _, err := NewSyntheticSegmentReader(nil, nil); err == nil {
		t.Fatal("nil db")
	}
	if _, err := NewSyntheticSegmentReader(db, map[string]Session{"bad": s}); err == nil {
		t.Fatal("token")
	}
}
