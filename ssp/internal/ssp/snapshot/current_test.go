package snapshot_test

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

func TestActivationRejectsBrokenProjection(t *testing.T) {
	snapshot.Reset()
	t.Cleanup(snapshot.Reset)
	if m, v, err := snapshot.Current(); !errors.Is(err, snapshot.ErrNoSnapshot) || m != nil || v != "" || snapshot.CurrentVersion() != "" {
		t.Fatal("expected empty snapshot")
	}
	before := snapshot.Loads()
	old := validManifest()
	if err := snapshot.Activate(old); err != nil {
		t.Fatal(err)
	}
	if snapshot.Activate(nil) == nil {
		t.Fatal("accepted nil")
	}
	for _, tc := range slices.Concat(invalidVersions(), invalidPublishers(), invalidProperties(), invalidPolicies(), invalidPlacements(), invalidSupplyEndpoints(), invalidDSPEndpoints(), invalidCreatives()) {
		t.Run(tc.name, func(t *testing.T) {
			next := validManifest()
			next.Version = snapshot.FormatVersion(13)
			tc.breakManifest(next)
			if snapshot.Activate(next) == nil {
				t.Fatal("accepted broken projection")
			}
			if m, v, err := snapshot.Current(); err != nil || m != old || v != old.Version || snapshot.CurrentVersion() != v || snapshot.Loads() != before+1 {
				t.Fatalf("changed serving snapshot: %p %q %v", m, v, err)
			}
		})
	}
}

func TestConcurrentActivationKeepsVersionAndPlacementTogether(t *testing.T) {
	snapshot.Reset()
	t.Cleanup(snapshot.Reset)
	publish := func(n uint64) {
		m := validManifest()
		m.Version = snapshot.FormatVersion(n)
		p := m.Placements[placementID]
		p.Name = m.Version
		m.Placements[placementID] = p
		if err := snapshot.Activate(m); err != nil {
			t.Fatal(err)
		}
	}
	publish(1)
	old, version, err := snapshot.Current()
	if err != nil {
		t.Fatal(err)
	}
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 1000 {
				m, v, err := snapshot.Current()
				if err != nil || m.Version != v || m.Placements[placementID].Name != v {
					t.Errorf("inconsistent placement at %q: %v", v, err)
					return
				}
			}
		})
	}
	for i := uint64(2); i <= 100; i++ {
		publish(i)
	}
	readers.Wait()
	if snapshot.CurrentVersion() != snapshot.FormatVersion(100) || version != snapshot.FormatVersion(1) || old.Placements[placementID].Name != version {
		t.Fatal("unexpected final or retained projection")
	}
}

type invalidProjection struct {
	name          string
	breakManifest func(*snapshot.Manifest)
}

func invalidVersions() []invalidProjection {
	return []invalidProjection{{"short version", func(m *snapshot.Manifest) { m.Version = "13" }},
		{"nondecimal version", func(m *snapshot.Manifest) { m.Version = strings.Repeat("0", 19) + "a" }},
	}
}

func invalidPublishers() []invalidProjection {
	return []invalidProjection{{"publisher/ID", func(m *snapshot.Manifest) {
		v := m.Publishers[publisherID]
		v.ID = propertyID
		m.Publishers[publisherID] = v
	}},
		{"publisher/Status", func(m *snapshot.Manifest) {
			v := m.Publishers[publisherID]
			v.Status = "bad"
			m.Publishers[publisherID] = v
		}},
	}
}

func invalidProperties() []invalidProjection {
	return []invalidProjection{{"property/ID", func(m *snapshot.Manifest) {
		v := m.Properties[propertyID]
		v.ID = publisherID
		m.Properties[propertyID] = v
	}},
		{"property/Status", func(m *snapshot.Manifest) {
			v := m.Properties[propertyID]
			v.Status = "bad"
			m.Properties[propertyID] = v
		}},
		{"property/PublisherID", func(m *snapshot.Manifest) {
			v := m.Properties[propertyID]
			v.PublisherID = dspID
			m.Properties[propertyID] = v
		}},
	}
}

func invalidPolicies() []invalidProjection {
	return []invalidProjection{{"policy/ID", func(m *snapshot.Manifest) {
		v := m.AuctionPolicies[policyID]
		v.ID = dspID
		m.AuctionPolicies[policyID] = v
	}},
		{"policy/At", func(m *snapshot.Manifest) {
			v := m.AuctionPolicies[policyID]
			v.At = 2
			m.AuctionPolicies[policyID] = v
		}},
		{"policy/TieBreaker", func(m *snapshot.Manifest) {
			v := m.AuctionPolicies[policyID]
			v.TieBreaker = ""
			m.AuctionPolicies[policyID] = v
		}},
		{"policy/FloorEnforcement", func(m *snapshot.Manifest) {
			v := m.AuctionPolicies[policyID]
			v.FloorEnforcement = ""
			m.AuctionPolicies[policyID] = v
		}},
		{"policy/CurrencyPolicy", func(m *snapshot.Manifest) {
			v := m.AuctionPolicies[policyID]
			v.CurrencyPolicy = ""
			m.AuctionPolicies[policyID] = v
		}},
		{"policy/Status", func(m *snapshot.Manifest) {
			v := m.AuctionPolicies[policyID]
			v.Status = "bad"
			m.AuctionPolicies[policyID] = v
		}},
	}
}

func invalidPlacements() []invalidProjection {
	return []invalidProjection{{"placement/ID", func(m *snapshot.Manifest) {
		v := m.Placements[placementID]
		v.ID = dspID
		m.Placements[placementID] = v
	}},
		{"placement/PropertyID", func(m *snapshot.Manifest) {
			v := m.Placements[placementID]
			v.PropertyID = dspID
			m.Placements[placementID] = v
		}},
		{"placement/AuctionPolicyID", func(m *snapshot.Manifest) {
			v := m.Placements[placementID]
			v.AuctionPolicyID = dspID
			m.Placements[placementID] = v
		}},
		{"placement/Width", func(m *snapshot.Manifest) {
			v := m.Placements[placementID]
			v.Width = 4097
			m.Placements[placementID] = v
		}},
		{"placement/FloorCPMMicros", func(m *snapshot.Manifest) {
			v := m.Placements[placementID]
			v.FloorCPMMicros = -1
			m.Placements[placementID] = v
		}},
		{"placement/Currency", func(m *snapshot.Manifest) {
			v := m.Placements[placementID]
			v.Currency = "usd"
			m.Placements[placementID] = v
		}},
		{"placement/Status", func(m *snapshot.Manifest) {
			v := m.Placements[placementID]
			v.Status = "bad"
			m.Placements[placementID] = v
		}},
	}
}

func invalidSupplyEndpoints() []invalidProjection {
	return []invalidProjection{{"supply/ID", func(m *snapshot.Manifest) {
		v := m.SupplyEndpoints[supplyID]
		v.ID = dspID
		m.SupplyEndpoints[supplyID] = v
	}},
		{"supply/PropertyID", func(m *snapshot.Manifest) {
			v := m.SupplyEndpoints[supplyID]
			v.PropertyID = dspID
			m.SupplyEndpoints[supplyID] = v
		}},
		{"supply/CredentialSHA256", func(m *snapshot.Manifest) {
			v := m.SupplyEndpoints[supplyID]
			v.CredentialSHA256 = strings.Repeat("A", 64)
			m.SupplyEndpoints[supplyID] = v
		}},
		{"supply/RateLimitPerSecond", func(m *snapshot.Manifest) {
			v := m.SupplyEndpoints[supplyID]
			v.RateLimitPerSecond = -1
			m.SupplyEndpoints[supplyID] = v
		}},
	}
}

func invalidDSPEndpoints() []invalidProjection {
	return []invalidProjection{{"dsp/ID", func(m *snapshot.Manifest) { v := m.DSPEndpoints[dspID]; v.ID = supplyID; m.DSPEndpoints[dspID] = v }},
		{"dsp/TimeoutMS", func(m *snapshot.Manifest) { v := m.DSPEndpoints[dspID]; v.TimeoutMS = 5001; m.DSPEndpoints[dspID] = v }},
		{"dsp/Status", func(m *snapshot.Manifest) { v := m.DSPEndpoints[dspID]; v.Status = "bad"; m.DSPEndpoints[dspID] = v }},
		{"dsp/CallbackHosts", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID]
			v.CallbackHosts = nil
			m.DSPEndpoints[dspID] = v
		}},
	}
}

func invalidCreatives() []invalidProjection {
	return []invalidProjection{{"creative/ID", func(m *snapshot.Manifest) {
		v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
		v.ID = dspID
		m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
	}},
		{"creative/AssetRef", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.AssetRef = "bad"
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
		{"creative/AssetSHA256", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.AssetSHA256 = "bad"
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
		{"creative/Height", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.Height = 0
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
		{"creative/MIMEType", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.MIMEType = "text/html"
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
		{"creative/LandingURLHost", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.LandingURLHost = ""
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
		{"creative/Status", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.Status = "bad"
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
		{"creative/ReviewState", func(m *snapshot.Manifest) {
			v := m.DSPEndpoints[dspID].CreativeWhitelist[creativeID]
			v.ReviewState = "bad"
			m.DSPEndpoints[dspID].CreativeWhitelist[creativeID] = v
		}},
	}
}
