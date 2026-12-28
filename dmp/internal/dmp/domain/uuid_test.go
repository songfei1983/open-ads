package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/domain"
)

func TestNewUUIDv7(t *testing.T) {
	before := time.Now().UTC().Add(-time.Second)

	id, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if err := domain.ValidateUUID32(id); err != nil {
		t.Fatalf("generated id failed validation: %v", err)
	}

	ts, err := domain.TimestampFromUUIDv7(id)
	if err != nil {
		t.Fatalf("failed to extract timestamp: %v", err)
	}

	after := time.Now().UTC().Add(time.Second)
	if ts.Before(before) || ts.After(after) {
		t.Errorf("timestamp %v outside expected window [%v, %v]", ts, before, after)
	}
}

func TestTimestampUUIDBoundaries(t *testing.T) {
	const id = "ffffffffffff70008000000000000000"
	for _, bad := range []string{id[:31], id + "0", "F" + id[1:], id[:31] + "g"} {
		if ts, err := domain.TimestampFromUUIDv7(bad); !errors.Is(err, domain.ErrInvalidUUID) || !ts.IsZero() {
			t.Errorf("%q returned %v, %v", bad, ts, err)
		}
	}
	if ts, err := domain.TimestampFromUUIDv7(id); err != nil || ts.UnixMilli() != 1<<48-1 || ts.Location() != time.UTC {
		t.Fatalf("maximum timestamp: %v, %v", ts, err)
	}
}
