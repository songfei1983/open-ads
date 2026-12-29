//go:build inventorylive

// Package synthetic assembles a local, signed, explicitly routed supply listener.
package synthetic

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"

	"github.com/songfei1983/open-ads/identity/rbac"
	adapter "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/control"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

type Route = adapter.LossRoute
type Creative = snapshot.Creative

func Supply(iam, supply, demand *sql.DB, session map[string]rbac.Session, route Route) (http.Handler, error) {
	return control.NewRoutedSupply(iam, supply, demand, session, slog.Default(), &route)
}

// Provision creates isolated media inventory through the real SQL publisher.
// The operator supplies collision IDs only on a fresh synthetic primary.
func Provision(ctx context.Context, db *sql.DB, addr, password, key string, r Route) error {
	s, err := control.NewSQLStore(db, r.Tenant)
	if err != nil {
		return err
	}
	if err := s.EnsureTenant(ctx, "local"); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "INSERT INTO publisher(tenant_id,publisher_id,name,status,version,created_at,updated_at) VALUES (UNHEX(?),UNHEX(?),'local','draft',1,NOW(),NOW())", r.Tenant, r.Publisher)
	if err != nil {
		return err
	}
	site, err := s.CreateProperty(ctx, control.PropertyInput{PublisherID: r.Publisher, Name: "local", Type: "site", ExternalID: "example.test"})
	if err != nil {
		return err
	}
	policy, err := s.CreateAuctionPolicy(ctx, control.AuctionPolicyInput{Name: "local"})
	if err != nil {
		return err
	}
	floor := r.CPM + 1000
	if r.Win {
		floor = r.CPM
	}
	slot, err := s.CreatePlacement(ctx, control.PlacementInput{PropertyID: site.ID, AuctionPolicyID: policy.ID, Name: "local", MediaType: "banner", Width: r.Creative.Width, Height: r.Creative.Height, FloorCPMMicros: floor, Currency: "USD", PrivacyPolicy: "consent_required", AllowedOrigins: []string{"https://example.test"}})
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, "UPDATE placement SET placement_id=UNHEX(?) WHERE tenant_id=UNHEX(?) AND placement_id=UNHEX(?)", r.Placement, r.Tenant, slot.ID)
	if err != nil {
		return err
	}
	ep, err := s.CreateSupplyEndpoint(ctx, control.SupplyEndpointInput{PropertyID: site.ID, Name: "local", Credential: key, RateLimitPerSecond: 100})
	if err != nil {
		return err
	}
	for _, obj := range [][2]string{{control.AggregatePublisher, r.Publisher}, {control.AggregateProperty, site.ID}, {control.AggregateAuctionPolicy, policy.ID}, {control.AggregatePlacement, r.Placement}, {control.AggregateSupplyEndpoint, ep.ID}} {
		if r.Win && obj[0] == control.AggregatePlacement {
			continue
		}
		if _, err := s.Publish(ctx, obj[0], obj[1], 1); err != nil {
			return err
		}
	}
	_, err = s.PublishPending(ctx, &valkey.Client{Address: addr, Password: password})
	return err
}

// Inventory exposes the same owned placement routes used by Console.
func Inventory(iam, supply, demand *sql.DB, id rbac.ID, sessions map[string]rbac.Session) (http.Handler, error) {
	return control.NewSyntheticInventoryHandler(iam, supply, demand, []rbac.ID{id}, sessions)
}

func Flush(ctx context.Context, db *sql.DB, tenant, addr, password string) error {
	s, err := control.NewSQLStore(db, tenant)
	if err != nil {
		return err
	}
	_, err = s.PublishPending(ctx, &valkey.Client{Address: addr, Password: password})
	return err
}
