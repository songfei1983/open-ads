package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQuarantineResolutionIsTenantScoped(t *testing.T) {
	s := controlStore(t)
	h := NewHandler(s, "test-admin")
	id := strings.Repeat("1", 32)
	_, err := s.db.ExecContext(t.Context(), `INSERT INTO dsp_notice_quarantine
(tenant_id,quarantine_id,reservation_id,source_event_key,outcome,reason_code,payload_hash,status,received_at)
VALUES (?,UNHEX(?),UNHEX(?),UNHEX(REPEAT('a',64)),'loss','conflict',UNHEX(REPEAT('b',64)),'pending',UTC_TIMESTAMP())`, s.tenantID, id, id)
	if err != nil {
		t.Fatal(err)
	}
	path := "quarantine/" + id + "/resolve"
	other := NewHandler(controlStore(t), "test-admin")
	adminCall(t, other, "POST", path, nil, 404, nil)
	adminCall(t, h, "POST", path, map[string]string{"unsupported": "yes"}, 422, nil)
	adminCall(t, h, "POST", path, map[string]string{"reason": strings.Repeat("x", 513)}, 422, nil)
	var rows []QuarantineRecord
	adminCall(t, h, "GET", "quarantine", nil, 200, &rows)
	if len(rows) != 1 || rows[0].Status != "pending" || rows[0].ResolvedAt != "" {
		t.Fatalf("unexpected resolution: %+v", rows)
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/admin/v1/"+path, strings.NewReader(`{"reason":" checked "}`))
	req.Header.Set("X-Actor", "forged")
	for _, code := range []int{401, 200} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatal(w.Code)
		}
		req.Header.Set("Authorization", "Bearer test-admin")
	}
	adminCall(t, h, "POST", path, nil, 200, nil)
	adminCall(t, h, "GET", "quarantine", nil, 200, &rows)
	if len(rows) != 1 || rows[0].ResolutionPrincipal != "service:dsp-admin" || rows[0].Status != "resolved" || rows[0].ResolutionReason != "checked" || rows[0].ResolvedAt == "" {
		t.Fatalf("resolution overwritten: %+v", rows)
	}
}

func TestPublishedVideoSurvivesDraftEdit(t *testing.T) {
	s := controlStore(t)
	h := NewHandler(s, "test-admin")
	video := VASTCreative{LineItemID: strings.Repeat("a", 32), Title: "Published", Width: 640, Height: 360, Duration: 15, MediaURL: "https://media.example.test/ad.mp4", ClickURL: "https://ads.example.test/landing", ImpressionURL: "https://ads.example.test/impression"}
	adminCall(t, h, "POST", "vast-creatives", video, 201, &video)
	if video.Version != 1 || video.PublishStatus != "draft" {
		t.Fatalf("draft = %+v", video)
	}
	path := "vast-creatives/" + video.ID
	for _, tc := range []struct{ version, status int }{{0, 400}, {2, 409}, {1, 202}, {1, 409}} {
		adminCall(t, h, "POST", path+"/publish", map[string]int{"version": tc.version}, tc.status, nil)
	}
	video.Title = "Edited"
	adminCall(t, h, "PUT", path, video, 200, nil)
	adminCall(t, h, "PUT", path, video, 409, nil)
	var list []VASTCreative
	adminCall(t, h, "GET", "vast-creatives", nil, 200, &list)
	if len(list) != 1 || list[0].Title != "Edited" || list[0].Version != 2 || list[0].PublishedVersion != 1 {
		t.Fatalf("draft history: %+v", list)
	}
	published, err := s.VideoCreatives(t.Context())
	if err != nil || len(published) != 1 || published[0].Title != "Published" {
		t.Fatalf("serving videos = %+v %v", published, err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/admin/v1/"+path+"/vast", nil)
	req.Header.Set("Authorization", "Bearer test-admin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<AdTitle>Edited</AdTitle>") || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/xml") {
		t.Fatalf("preview = %d %s", w.Code, w.Body)
	}
	checkRegistrySync(t, s, published[0])
}

func checkRegistrySync(t *testing.T, s *SQLStore, video VASTCreative) {
	t.Helper()
	target := strings.Repeat("b", 32)
	meta, err := video.Metadata(strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sync-secret" || r.URL.Path != "/internal/v1/dsp-endpoints/"+target+"/creative-registry:upsert" || r.Method != "POST" {
			t.Error("unexpected sync destination or credentials")
		}
		var payload creativeRegistryPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Creatives) != 1 || payload.Creatives[0].AssetSHA256 != meta.Hash || payload.Creatives[0].CreativeID != video.ID {
			t.Errorf("wrong registry: %+v %v", payload, err)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	h := NewHandler(s, "test-admin", SSPSyncConfig{BaseURL: server.URL, Token: "sync-secret"})
	path := "ssp/creative-registry/sync"
	adminCall(t, h, "POST", path, nil, 422, nil)
	body := map[string]string{"dsp_endpoint_id": strings.ToUpper(target)}
	adminCall(t, h, "POST", path, body, 200, nil)
	server.Close()
	adminCall(t, h, "POST", path, body, 502, nil)
}

func TestInvalidVideoContracts(t *testing.T) {
	h := NewHandler(&SQLStore{}, "test-admin")
	id := strings.Repeat("a", 32)
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "vast-creatives", VASTCreative{LineItemID: "bad"}},
		{"POST", "vast-creatives", VASTCreative{LineItemID: id}},
		{"POST", "vast-creatives", VASTCreative{Width: 10001}},
		{"POST", "vast-creatives", VASTCreative{Duration: -1}},
		{"PUT", "vast-creatives/bad", VASTCreative{}},
		{"PUT", "vast-creatives/" + id, VASTCreative{Width: 4097}},
		{"PUT", "vast-creatives/" + id, VASTCreative{}},
		{"POST", "vast-creatives/bad/publish", nil},
		{"GET", "vast-creatives/bad/vast", nil},
	} {
		adminCall(t, h, tc.method, tc.path, tc.body, 400, nil)
	}
}

func TestVideoStorageUnavailable(t *testing.T) {
	id := strings.Repeat("a", 32)
	path := "vast-creatives/" + id
	h := NewHandler(nil, "test-admin")
	for _, tc := range []struct{ method, path string }{
		{"GET", "vast-creatives"}, {"POST", "vast-creatives"}, {"PUT", path}, {"POST", path + "/publish"}, {"GET", path + "/vast"},
	} {
		var result map[string]string
		adminCall(t, h, tc.method, tc.path, nil, 503, &result)
		if result["code"] != "unavailable" {
			t.Errorf("%s %s = %v", tc.method, tc.path, result)
		}
	}
}

func TestVideoStoreFailureDoesNotReportSuccess(t *testing.T) {
	s := controlStore(t)
	h := NewHandler(s, "test-admin")
	path := "vast-creatives/" + strings.Repeat("a", 32)
	adminCall(t, h, "GET", path+"/vast", nil, 404, nil)
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	video := VASTCreative{Title: "Video", MediaURL: "https://example.test/media", ClickURL: "https://example.test/click", ImpressionURL: "https://example.test/view", Width: 640, Height: 360, Duration: 6, Version: 1}
	for _, tc := range []struct {
		method, path string
		input        any
	}{
		{"GET", "vast-creatives", nil}, {"GET", path + "/vast", nil}, {"POST", "vast-creatives", video}, {"PUT", path, video}, {"POST", path + "/publish", map[string]int{"version": 1}},
	} {
		var result map[string]string
		adminCall(t, h, tc.method, tc.path, tc.input, 500, &result)
		if result["code"] != "internal_error" || strings.Contains(result["message"], "database") {
			t.Errorf("unsafe failure: %v", result)
		}
	}
}

func TestConcurrentQuarantineResolution(t *testing.T) {
	s := controlStore(t)
	ctx := t.Context()
	id := strings.Repeat("2", 32)
	_, err := s.db.ExecContext(ctx, `INSERT INTO dsp_notice_quarantine
	(tenant_id,quarantine_id,reservation_id,source_event_key,outcome,reason_code,payload_hash,status,received_at)
	VALUES (?,UNHEX(?),UNHEX(?),UNHEX(REPEAT('c',64)),'loss','conflict',UNHEX(REPEAT('b',64)),'pending',UTC_TIMESTAMP())`, s.tenantID, id, id)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	done := make(chan error, 8)
	for i := range 8 {
		go func() { <-start; done <- s.ResolveQuarantine(ctx, id, strings.Repeat("x", i+1)) }()
	}
	close(start)
	for range 8 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	read := func() string {
		var receipt string
		err := s.db.QueryRowContext(ctx, `SELECT CONCAT(resolution_reason,':',resolved_at) FROM dsp_notice_quarantine
		 WHERE tenant_id=? AND quarantine_id=UNHEX(?) AND status='resolved' AND resolution_principal='service:dsp-admin' AND resolved_by IS NULL`, s.tenantID, id).Scan(&receipt)
		if err != nil {
			t.Fatal(err)
		}
		return receipt
	}
	before := read()
	if err := s.ResolveQuarantine(ctx, id, "replacement"); err != nil || read() != before {
		t.Fatal(before, err)
	}
}
