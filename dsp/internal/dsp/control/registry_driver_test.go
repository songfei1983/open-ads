package control

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestVideoDraftAndPublication(t *testing.T) {
	video := VASTCreative{LineItemID: ctlItem, Title: "Published", Width: 640, Height: 360, Duration: 15, MediaURL: "https://media.example.test/ad.mp4", ClickURL: "https://ads.example.test/landing", ImpressionURL: "https://ads.example.test/impression"}
	const root = "vast-creatives"
	request := func(method, path string, in any, status int, out any, steps ...dbCall) {
		t.Helper()
		adminCall(t, NewHandler(contractStore(t, steps...), "test-admin"), method, path, in, status, out)
	}
	request("POST", root, video, 201, &video, tenantCall("INSERT INTO dsp_vast_creative").bind(9, ctlItem))
	if len(video.ID) != 32 || video.Version != 1 || video.PublishStatus != "draft" {
		t.Fatal(video)
	}
	path := root + "/" + video.ID
	publish := tenantCall("AND published_version<version").bind(1, video.ID).bind(2, int64(1))
	version := map[string]int{"version": 1}
	request("POST", path+"/publish", version, 202, nil, publish)
	publish.count = 0
	request("POST", path+"/publish", version, 409, nil, publish)
	request("POST", path+"/publish", version, 500, nil, publish.fail(errStorage))
	list := tenantCall("FROM dsp_vast_creative", video.ID, video.Title, video.MediaURL, video.ImpressionURL, video.ClickURL, 640, 360, 15, ctlItem, 1, 1)
	var rows []VASTCreative
	request("GET", root, nil, 200, &rows, list)
	if len(rows) != 1 || rows[0].PublishStatus != "published" {
		t.Fatal(rows)
	}
	request("GET", path+"/vast", nil, 200, nil, list)
	request("GET", root+"/"+ctlCampaign+"/vast", nil, 404, nil, list)
	request("GET", path+"/vast", nil, 500, nil, list.fail(errStorage))
	video.Title = "Edited"
	update := call("version=version+1 WHERE tenant_id=? AND creative_id=? AND version=?").bind(0, video.Title).bind(8, raw(ctlTenant)).bind(9, video.ID).bind(10, int64(1))
	read := tenantCall("SELECT published_version").bind(1, video.ID)
	request("PUT", path, video, 500, nil, update, read.fail(errStorage))
	request("PUT", path, video, 500, nil, update.fail(errStorage))
	stale := update
	stale.count = 0
	request("PUT", path, video, 409, nil, stale)
	request("PUT", path, video, 200, &video, update, tenantCall("SELECT published_version", 1))
	if video.Version != 2 || video.PublishedVersion != 1 || video.PublishStatus != "draft" {
		t.Fatal(video)
	}
	request("GET", root, nil, 500, nil, tenantCall("FROM dsp_vast_creative", "malformed"))
	request("GET", root, nil, 500, nil, list.fail(errStorage))
	request("POST", root, video, 500, nil, tenantCall("INSERT INTO dsp_vast_creative").fail(errStorage))
}

type registryTransport func(*http.Request) (*http.Response, error)

func (f registryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRegistryOnlySendsPublishedAssets(t *testing.T) {
	const path = "ssp/creative-registry/sync"
	video := VASTCreative{ID: ctlCreative, LineItemID: ctlItem, Title: "Published", Width: 640, Height: 360, Duration: 15, MediaURL: "https://media.example.test/ad.mp4", ClickURL: "https://ads.example.test/landing", ImpressionURL: "https://ads.example.test/impression"}
	data, err := json.Marshal(video)
	if err != nil {
		t.Fatal(err)
	}
	banners := tenantCall("aggregate_type = 'creative'", raw(ctlCampaign), 12, `{"Active":true,"AssetMeta":{"Hash":"digest","AssetRef":"registered","Host":"ads.example.test"}}`)
	videos := tenantCall("published_version>0 AND published_payload IS NOT NULL", data)
	for _, status := range []int{200, 403, 0} {
		called := false
		transport := registryTransport(func(r *http.Request) (*http.Response, error) {
			called = true
			defer closeResource(r.Body)
			var p creativeRegistryPayload
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Fatal(err)
			}
			checkRegistryRequest(t, r, p)
			if status == 0 {
				return nil, errors.New("private transport detail")
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"accepted":true}`))}, nil
		})
		cfg := SSPSyncConfig{BaseURL: "https://ssp.example.test", Token: "internal", Client: &http.Client{Transport: transport}}
		want := 502
		if status == 200 {
			want = 200
		}
		var result map[string]any
		adminCall(t, NewHandler(contractStore(t, banners, videos), "test-admin", cfg), "POST", path, map[string]string{"dsp_endpoint_id": " AA-BB "}, want, &result)
		if !called || status == 200 && result["accepted"] != true || status != 200 && result["accepted"] != nil {
			t.Fatal(result)
		}
	}
	cfg := SSPSyncConfig{BaseURL: "https://ssp.example.test", Token: "internal"}
	adminCall(t, NewHandler(contractStore(t), "test-admin", cfg), "POST", path, nil, 422, nil)
	cfg.EndpointID = ctlItem
	for _, steps := range [][]dbCall{{banners.fail(errStorage)}, {banners, videos.fail(errStorage)}, {banners, tenantCall("SELECT published_payload", "{")}, {tenantCall("aggregate_type = 'creative'", raw(ctlCampaign), 1, "{")}} {
		adminCall(t, NewHandler(contractStore(t, steps...), "test-admin", cfg), "POST", path, nil, 500, nil)
	}
}

func checkRegistryRequest(t *testing.T, r *http.Request, p creativeRegistryPayload) {
	if r.Method != "POST" || r.URL.Path != "/internal/v1/dsp-endpoints/aabb/creative-registry:upsert" || r.Header.Get("Authorization") != "Bearer internal" || len(p.Creatives) != 2 || p.Creatives[0].Version != 12 || p.Creatives[1].CreativeID != ctlCreative || p.Creatives[1].LandingURLHost != "ads.example.test" {
		t.Fatalf("%v %+v", r.URL, p)
	}
}
