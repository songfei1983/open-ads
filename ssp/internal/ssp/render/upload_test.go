package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
)

func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestReadStoreUploadStoresValidatedPNG(t *testing.T) {
	store, err := NewReadStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	payload := testPNG(t, 4, 2)
	tenant := strings.Repeat("a", 32)
	result, err := store.Upload(tenant, payload)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(digest[:])
	if result.AssetSHA256 != wantSHA || result.AssetRef != "as:"+tenant+":"+wantSHA {
		t.Fatalf("unexpected digest/reference: %+v", result)
	}
	if result.WidthPx != 4 || result.HeightPx != 2 || result.MIMEType != "image/png" || result.SizeBytes != len(payload) {
		t.Fatalf("unexpected derived metadata: %+v", result)
	}
	stored, err := store.Read(result.AssetRef, result.AssetSHA256)
	if err != nil || !bytes.Equal(stored, payload) {
		t.Fatalf("uploaded image not readable: %v", err)
	}
	again, err := store.Upload(tenant, payload)
	if err != nil || again.AssetRef != result.AssetRef {
		t.Fatalf("idempotent re-upload failed: %+v %v", again, err)
	}
}

func TestReadStoreUploadRejectsInvalidInput(t *testing.T) {
	store, err := NewReadStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tenant := strings.Repeat("a", 32)
	if _, err := store.Upload(tenant, []byte("not an image")); !errors.Is(err, ErrUploadUnsupported) {
		t.Fatalf("expected unsupported image, got %v", err)
	}
	if _, err := store.Upload("../../escape", testPNG(t, 1, 1)); !errors.Is(err, ErrUploadInvalid) {
		t.Fatalf("expected invalid tenant, got %v", err)
	}
	if _, err := store.Upload(tenant, make([]byte, MaxUploadBytes+1)); !errors.Is(err, ErrUploadTooLarge) {
		t.Fatalf("expected oversized upload, got %v", err)
	}
}
