//go:build integration

package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

func TestPublishedProjectionTenantBoundary(t *testing.T) {
	owner, empty := controlStore(t), controlStore(t)
	campaign := publishedCampaign(t, NewHandler(owner, "test-admin"))
	ctx := t.Context()
	published, err := owner.LoadPublishedManifest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.RefreshPublished(ctx); err != nil {
		t.Fatal(err)
	}
	if other, err := empty.LoadPublishedManifest(ctx); err == nil || other != nil {
		t.Fatal("empty tenant read another tenant's projection")
	}
	if err := empty.RefreshPublished(ctx); err == nil {
		t.Fatal("empty tenant activated a projection")
	}
	active, v, err := snapshot.LoadCurrent()
	if err != nil || v != published.Version || active.Version != v || len(active.Campaigns) != 1 || active.Campaigns[campaign.ID].ID != campaign.ID {
		t.Fatalf("lost published campaign after rejected refresh: version %q, error %v", v, err)
	}
}

func TestCampaignPublishLockCancellationAndReplay(t *testing.T) {
	s := controlStore(t)
	c := publishedCampaign(t, NewHandler(s, "test-admin"))
	ctx := t.Context()
	before, err := s.LoadPublishedManifest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackTx(tx)
	var version uint64
	if err := tx.QueryRowContext(ctx, "SELECT version FROM campaign WHERE tenant_id=? AND campaign_id=? FOR UPDATE", s.tenantID, raw(c.ID)).Scan(&version); err != nil {
		t.Fatal(err)
	}
	blocked, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if event, err := s.Publish(blocked, "campaign", c.ID, version); event != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked publication %q %v", event, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	after, err := s.LoadPublishedManifest(ctx)
	if err != nil || after.Version != before.Version {
		t.Fatalf("projection changed after cancellation: %+v %v", after, err)
	}
	assertCampaignEvents(t, s, c.ID, version, 1)
	// The current store accepts a second publication of the same draft version.
	// Check the actual event count separately from the single current projection.
	if _, err := s.Publish(ctx, "campaign", c.ID, version); err != nil {
		t.Fatal(err)
	}
	assertCampaignEvents(t, s, c.ID, version, 2)
	replay, err := s.LoadPublishedManifest(ctx)
	if err != nil || replay.Version <= before.Version || len(replay.Campaigns) != 1 || !replay.Campaigns[c.ID].Active {
		t.Fatalf("replayed projection %+v %v", replay, err)
	}
}

func assertCampaignEvents(t *testing.T, s *SQLStore, id string, version uint64, want int) {
	t.Helper()
	var count int
	err := s.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM dsp_config_outbox
 WHERE tenant_id=? AND aggregate_type='campaign' AND aggregate_id=? AND aggregate_version=?`, s.tenantID, raw(id), version).Scan(&count)
	if err != nil || count != want {
		t.Fatalf("campaign events %d, want %d: %v", count, want, err)
	}
}
