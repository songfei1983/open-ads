package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func controlRequest(t *testing.T, h http.Handler, token, method, path string, body any, want int) []byte {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if raw, ok := body.(string); ok {
		data = []byte(raw)
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(data))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w.Body.Bytes()
}

func TestManagementBoundaries(t *testing.T) {
	admin := NewAdminHandler(nil, "admin", nil, nil)
	internal := NewInternalHandler(nil, "sync", nil)
	const registry = "/internal/v1/dsp-endpoints/id/creative-registry:upsert"
	controlRequest(t, internal, "admin", "POST", registry, nil, 401)
	controlRequest(t, internal, "sync", "GET", registry, nil, 405)
	controlRequest(t, internal, "sync", "POST", registry, "{} {}", 400)
	controlRequest(t, NewInternalHandler(nil, "", nil), "sync", "POST", registry, nil, 503)
	for _, resource := range []string{"publishers", "properties", "auction-policies", "placements", "supply-endpoints", "dsp-endpoints"} {
		path := "/admin/v1/" + resource
		controlRequest(t, admin, "sync", "POST", path, nil, 401)
		controlRequest(t, admin, "", "POST", path+"/id:publish", nil, 401)
		controlRequest(t, admin, "admin", "POST", path, `{"unknown":1}`, 400)
		controlRequest(t, admin, "admin", "PUT", path+"/id", "{} {}", 400)
		controlRequest(t, admin, "admin", "POST", path+"/id:publish", "{", 400)
		controlRequest(t, admin, "admin", "DELETE", path+"/id", nil, 405)
	}
	controlRequest(t, admin, "admin", "POST", "/admin/v1/supply-endpoints", strings.Repeat(" ", 1<<20)+"{}", 413)
	controlRequest(t, admin, "admin", "GET", "/admin/v1/config-outbox?limit=x", nil, 400)
	controlRequest(t, admin, "admin", "GET", "/admin/v1/runtime/instances", nil, 503)
}

func TestSupplyValidation(t *testing.T) {
	valid := SupplyEndpointInput{PropertyID: strings.Repeat("a", 32), Name: " supply ", Credential: strings.Repeat("x", 24), Version: 1}
	if err := ValidateSupplyEndpointInput(&valid, false); err != nil || valid.Name != "supply" || valid.ProtocolVersion != "openrtb2.6" || valid.Status != "active" {
		t.Fatal(valid, err)
	}
	for name, change := range map[string]func(*SupplyEndpointInput){
		"property":   func(v *SupplyEndpointInput) { v.PropertyID = "bad" },
		"name":       func(v *SupplyEndpointInput) { v.Name = " " },
		"protocol":   func(v *SupplyEndpointInput) { v.ProtocolVersion = "2.5" },
		"credential": func(v *SupplyEndpointInput) { v.Credential = strings.Repeat("x", 23) },
		"origin":     func(v *SupplyEndpointInput) { v.AllowedOrigins = []string{"https://example.test/path"} },
		"rate":       func(v *SupplyEndpointInput) { v.RateLimitPerSecond = -1 },
		"status":     func(v *SupplyEndpointInput) { v.Status = "invalid" },
		"version":    func(v *SupplyEndpointInput) { v.Version = 0 },
	} {
		v := valid
		change(&v)
		if ValidateSupplyEndpointInput(&v, false) == nil {
			t.Error(name)
		}
	}
}

func TestEndpointPublication(t *testing.T) {
	s, v := publicationStore(t)
	ctx := t.Context()
	admin := NewAdminHandler(s, "admin", nil, nil)
	call := func(method, path string, input any, want int) []byte {
		t.Helper()
		data := controlRequest(t, admin, "admin", method, "/admin/v1/"+path, input, want)
		if bytes.Contains(data, []byte(strings.Repeat("z", 24))) {
			t.Fatal("secret exposed")
		}
		return data
	}
	// Every update uses the original version twice to check optimistic locking.
	save := func(resource string, input any) string {
		t.Helper()
		var item struct {
			ID      string
			Version uint64
		}
		if err := json.Unmarshal(call("POST", resource, input, 201), &item); err != nil || item.ID == "" || item.Version != 1 {
			t.Fatal(item, err)
		}
		path := resource + "/" + item.ID
		if err := json.Unmarshal(call("PUT", path, input, 200), &item); err != nil || item.Version != 2 {
			t.Fatal(item, err)
		}
		call("PUT", path, input, 409)
		if !bytes.Contains(call("GET", resource, nil, 200), []byte(item.ID)) {
			t.Fatal(resource)
		}
		return item.ID
	}
	publish := func(resource, id string) { call("POST", resource+"/"+id+":publish", PublishRequest{Version: 2}, 202) }
	pub := save("publishers", PublisherInput{Name: "publisher", Version: 1})
	publish("publishers", pub)
	site := save("properties", PropertyInput{Name: "site", Type: "site", ExternalID: "example.test", PublisherID: pub, Version: 1})
	publish("properties", site)
	policy := save("auction-policies", AuctionPolicyInput{Name: "first", Version: 1})
	publish("auction-policies", policy)
	slot := save("placements", PlacementInput{Name: "banner", PropertyID: site, AuctionPolicyID: policy, MediaType: "banner", Width: 728, Height: 90, Currency: "USD", PrivacyPolicy: "consent_required", AllowedOrigins: []string{"https://example.test"}, Version: 1})
	publish("placements", slot)
	supply := SupplyEndpointInput{Name: "supply", PropertyID: site, Version: 1, RateLimitPerSecond: 9}
	sid := save("supply-endpoints", supply)
	path := "supply-endpoints/" + sid
	call("POST", path+":publish", PublishRequest{Version: 2}, 422)
	supply.Version = 2
	supply.Credential = strings.Repeat("z", 32)
	call("PUT", path, supply, 200)
	checkSupplyRace(t, s, sid)
	dsp := save("dsp-endpoints", DSPEndpointInput{Name: "bidder", BidURL: "https://bid.test/openrtb", CallbackHosts: []string{"bid.test"}, SigningSecret: strings.Repeat("z", 32), Version: 1})
	exerciseRegistry(t, s, dsp)
	if ok, err := s.PublishPending(ctx, v); err != nil || !ok {
		t.Fatal(ok, err)
	}
	readProjection(t, s, v)
	live, err := s.LoadPublishedManifest(ctx)
	if err != nil || live.SupplyEndpoints[sid].Version != 4 || live.DSPEndpoints[dsp].Version != 7 {
		t.Fatal("endpoint versions", err)
	}
}

func checkSupplyRace(t *testing.T, s *SQLStore, sid string) {
	t.Helper()
	ctx := t.Context()
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := s.Publish(ctx, AggregateSupplyEndpoint, sid, 3); results <- err }()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrVersionConflict) {
		t.Fatal(a, b)
	}
}
func exerciseRegistry(t *testing.T, s *SQLStore, id string) {
	t.Helper()
	ctx := t.Context()
	admin := NewAdminHandler(s, "admin", nil, nil)
	internal := NewInternalHandler(s, "sync", nil)
	base := "/admin/v1/dsp-endpoints/" + id
	reg := "/internal/v1/dsp-endpoints/" + id + "/creative-registry:upsert"
	hash := strings.Repeat("e", 64)
	entry := CreativeRegistration{CreativeID: strings.Repeat("c", 32), AssetRef: "as:" + s.TenantID() + ":" + hash, AssetSHA256: hash, Width: 728, Height: 90, MIMEType: "image/png", LandingURL: "https://example.test/ad", Version: 1}
	if err := ValidateCreativeRegistration(&entry); err != nil {
		t.Fatal(err)
	}
	syncEntry := func(want int) {
		controlRequest(t, internal, "sync", "POST", reg, CreativeRegistryUpsert{Creatives: []CreativeRegistration{entry}}, want)
	}
	syncEntry(422)
	controlRequest(t, admin, "admin", "POST", base+":publish", PublishRequest{Version: 2}, 202)
	bad := entry
	bad.AssetSHA256 = "invalid"
	if _, err := s.UpsertCreativeRegistry(ctx, id, []CreativeRegistration{entry, bad}); err == nil {
		t.Fatal("invalid second entry committed")
	}
	list, err := s.ListCreativeWhitelist(ctx, id)
	if err != nil || len(list.Whitelist) != 0 {
		t.Fatal("partial registry", err)
	}
	syncEntry(200)
	reviews := base + "/creative-reviews"
	decision := CreativeReviewDecision{Decision: "approve", Reviewer: "operator", Note: "verified"}
	controlRequest(t, admin, "sync", "POST", reviews+"/"+entry.CreativeID, decision, 401)
	controlRequest(t, admin, "admin", "POST", reviews+"/"+strings.Repeat("b", 32), decision, 404)
	check := func(state string, version uint64) {
		t.Helper()
		checkReview(t, s, id, entry.CreativeID, state, version)
	}
	check("pending", 4)
	controlRequest(t, admin, "admin", "POST", reviews+"/"+entry.CreativeID, decision, 200)
	check("approved", 5)
	entry.LandingURL = "https://example.test/changed"
	entry.Version++
	syncEntry(200)
	check("pending", 6)
	decision.Decision = "reject"
	controlRequest(t, admin, "admin", "POST", reviews+"/"+entry.CreativeID, decision, 200)
	check("rejected", 7)
	for _, suffix := range []string{"", "?creative_id=" + entry.CreativeID} {
		var history CreativeReviewHistoryResponse
		if err := json.Unmarshal(controlRequest(t, admin, "admin", "GET", reviews+suffix, nil, 200), &history); err != nil || len(history.Reviews) != 2 || history.Reviews[0].Decision != "rejected" || history.Reviews[1].Decision != "approved" || history.Reviews[1].Reviewer != "operator" {
			t.Fatal(history, err)
		}
	}
}
func checkReview(t *testing.T, s *SQLStore, id, creativeID, state string, version uint64) {
	admin := NewAdminHandler(s, "admin", nil, nil)
	base := "/admin/v1/dsp-endpoints/" + id
	t.Helper()
	live, err := s.LoadPublishedManifest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	endpoint := live.DSPEndpoints[id]
	if endpoint.Version != version || endpoint.CreativeWhitelist[creativeID].ReviewState != state {
		t.Fatal(state, version)
	}
	var items CreativeWhitelistResponse
	if err := json.Unmarshal(controlRequest(t, admin, "admin", "GET", base+"/creative-whitelist", nil, 200), &items); err != nil || len(items.Whitelist) != 1 || items.Whitelist[0].ReviewState != state {
		t.Fatal(items, err)
	}
}
