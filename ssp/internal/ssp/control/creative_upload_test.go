package control

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
)

func uploadRequest(t *testing.T, handler http.Handler, token string, payload []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "creative.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admin/v1/creative-assets", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestAdminCreativeAssetUpload(t *testing.T) {
	store, err := render.NewReadStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tenant := strings.Repeat("a", 32)
	handler := NewAdminHandler(&fakeStore{}, testToken, nil, slog.New(slog.NewTextHandler(io.Discard, nil)),
		WithCreativeAssetUploader(store, tenant))
	var imageBuffer bytes.Buffer
	if err := png.Encode(&imageBuffer, image.NewRGBA(image.Rect(0, 0, 3, 5))); err != nil {
		t.Fatal(err)
	}
	response := uploadRequest(t, handler, testToken, imageBuffer.Bytes())
	if response.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", response.Code, response.Body.String())
	}
	var result render.UploadResult
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.WidthPx != 3 || result.HeightPx != 5 || result.MIMEType != "image/png" || result.AssetSHA256 == "" {
		t.Fatalf("unexpected upload result: %+v", result)
	}
	if _, err := store.Read(result.AssetRef, result.AssetSHA256); err != nil {
		t.Fatalf("stored asset is not readable: %v", err)
	}
	if response := uploadRequest(t, handler, "", imageBuffer.Bytes()); response.Code != http.StatusUnauthorized {
		t.Fatalf("upload must require admin authentication, got %d", response.Code)
	}
	if response := uploadRequest(t, handler, testToken, []byte("not an image")); response.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415 for non-image upload, got %d: %s", response.Code, response.Body.String())
	}
}
