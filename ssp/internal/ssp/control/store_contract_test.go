package control

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

func TestControlRejectsMalformedProjections(t *testing.T) {
	for resource, kind := range map[string]string{"publishers": AggregatePublisher, "properties": AggregateProperty, "placements": AggregatePlacement, "auction-policies": AggregateAuctionPolicy, "supply-endpoints": AggregateSupplyEndpoint, "dsp-endpoints": AggregateDSPEndpoint} {
		got, ok := NormalizeAggregateType(" " + strings.ToUpper(resource) + " ")
		if !ok || got != kind {
			t.Error(resource)
		}
		if err := applyPublishedRow(&snapshot.Manifest{}, kind, "id", []byte("{")); err == nil {
			t.Error(kind)
		}
	}
	if _, ok := NormalizeAggregateType("unknown"); ok {
		t.Fatal("unknown resource")
	}
	if err := applyPublishedRow(&snapshot.Manifest{}, "unknown", "id", []byte("{}")); err == nil {
		t.Fatal("unknown projection")
	}
}

// sql.Open is lazy. A cancelled context must stop before a connection is needed.
func TestControlCancellation(t *testing.T) {
	db, err := sql.Open("mysql", "tcp(127.0.0.1:1)/unused")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	id := strings.Repeat("a", 32)
	s, err := NewSQLStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check := func(err error) {
		t.Helper()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("expected cancellation, got %v", err)
		}
	}
	check(s.EnsureTenant(ctx, ""))
	check(s.RefreshPublished(ctx))
	check(s.RetryOutbox(ctx, id))
	_, err = s.ListOutbox(ctx, "", 0)
	check(err)
	_, err = s.PublishPending(ctx, nil)
	check(err)
	_, err = s.Publish(ctx, AggregateSupplyEndpoint, id, 1)
	check(err)
	_, err = s.UpsertCreativeRegistry(ctx, id, []CreativeRegistration{{}})
	check(err)
	_, err = s.ReviewCreative(ctx, id, id, CreativeReviewDecision{Decision: "approve", Reviewer: "test"})
	check(err)
	_, err = s.ListCreativeReviews(ctx, id, id)
	check(err)
	_, err = s.ListCreativeWhitelist(ctx, id)
	check(err)
	_, err = s.ListPublishers(ctx)
	check(err)
	_, err = s.ListProperties(ctx)
	check(err)
	_, err = s.ListPlacements(ctx)
	check(err)
	_, err = s.ListAuctionPolicies(ctx)
	check(err)
	_, err = s.ListSupplyEndpoints(ctx)
	check(err)
	_, err = s.ListDSPEndpoints(ctx)
	check(err)
}

func TestControlWriteFailures(t *testing.T) {
	db, err := sql.Open("mysql", "tcp(127.0.0.1:1)/unused")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	s, err := NewSQLStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	admin := NewAdminHandler(s, "admin", nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for resource, input := range map[string]any{
		"publishers":       PublisherInput{Name: "publisher", Version: 1},
		"properties":       PropertyInput{Name: "site", Type: "site", ExternalID: "example.test", PublisherID: id, Version: 1},
		"auction-policies": AuctionPolicyInput{Name: "policy", Version: 1},
		"placements":       PlacementInput{Name: "banner", PropertyID: id, AuctionPolicyID: id, Width: 728, Height: 90, Currency: "USD", Version: 1},
		"supply-endpoints": SupplyEndpointInput{Name: "supply", PropertyID: id, Credential: strings.Repeat("x", 24), Version: 1},
		"dsp-endpoints":    DSPEndpointInput{Name: "bidder", BidURL: "https://bid.test", CallbackHosts: []string{"bid.test"}, Version: 1},
	} {
		path := "/admin/v1/" + resource
		controlRequest(t, admin, "admin", "POST", path, "{}", 422)
		controlRequest(t, admin, "admin", "PUT", path+"/"+id, "{}", 422)
		controlRequest(t, admin, "admin", "PUT", path+"/invalid", input, 404)
		for method, url := range map[string]string{"POST": path, "PUT": path + "/" + id} {
			data := controlRequest(t, admin, "admin", method, url, input, 500)
			if strings.Contains(string(data), "database is closed") {
				t.Error("driver error leaked", resource)
			}
		}
	}
}

func TestPublicationTenantIsolation(t *testing.T) {
	owner, _ := publicationStore(t)
	other, v := publicationStore(t)
	ctx := t.Context()
	if ok, err := other.PublishPending(ctx, v); ok || err != nil {
		t.Fatal(ok, err)
	}
	input := DSPEndpointInput{Name: "private", BidURL: "https://bid.test", CallbackHosts: []string{"bid.test"}}
	dsp, err := owner.CreateDSPEndpoint(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Version = 1
	_, err = other.UpdateDSPEndpoint(ctx, dsp.ID, input)
	missing := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrNotFound) {
			t.Error(err)
		}
	}
	missing(err)
	_, err = other.Publish(ctx, AggregateDSPEndpoint, dsp.ID, 1)
	missing(err)
	_, err = other.ListCreativeWhitelist(ctx, dsp.ID)
	missing(err)
	_, err = other.ListCreativeReviews(ctx, dsp.ID, "")
	missing(err)
	_, err = other.UpsertCreativeRegistry(ctx, dsp.ID, []CreativeRegistration{{}})
	missing(err)
	_, err = other.ReviewCreative(ctx, dsp.ID, dsp.ID, CreativeReviewDecision{Decision: "approve", Reviewer: "test"})
	missing(err)
	if _, err = owner.Publish(ctx, AggregateDSPEndpoint, dsp.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = other.LoadPublishedManifest(ctx); !errors.Is(err, ErrNoPublishedConfig) {
		t.Fatal(err)
	}
}
