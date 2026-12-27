//go:build integration

package control

import (
	"testing"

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
