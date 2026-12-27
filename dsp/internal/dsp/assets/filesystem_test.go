package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const assetTenant = "0123456789abcdef0123456789abcdef"

func testFiles(t *testing.T) (*FileStore, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, dir
}

func encodedImage(t *testing.T, width int, format string) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, width, 1))
	var err error
	if format == "jpeg" {
		err = jpeg.Encode(&b, img, nil)
	} else {
		err = png.Encode(&b, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAssetFormats(t *testing.T) {
	s, _ := testFiles(t)
	ctx := t.Context()
	// Single lossless WebP pixel.
	webp, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
	if err != nil {
		t.Fatal(err)
	}
	for format, data := range map[string][]byte{"png": encodedImage(t, 1, "png"), "jpeg": encodedImage(t, 1, "jpeg"), "webp": webp} {
		hash := fmt.Sprintf("%x", sha256.Sum256(data))
		m, err := s.Put(ctx, assetTenant, bytes.NewReader(data), hash)
		want := Metadata{AssetRef: "as:" + assetTenant + ":" + hash, SHA256: hash, MIMEType: "image/" + format, Width: 1, Height: 1, SizeBytes: int64(len(data))}
		if err != nil || m != want {
			t.Fatal(format, m, err)
		}
		if err = s.Verify(ctx, assetTenant, m.AssetRef, hash); err != nil {
			t.Fatal(err)
		}
		f, size, err := s.Open(ctx, assetTenant, hash)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(f)
		if closeErr := f.Close(); closeErr != nil || err != nil || size != m.SizeBytes || !bytes.Equal(got, data) {
			t.Fatal(format, err, closeErr)
		}
	}
	checkWebPChunks(t, s, webp)
}
func checkWebPChunks(t *testing.T, s *FileStore, webp []byte) {
	t.Helper()
	ctx := t.Context()
	animated := append(bytes.Clone(webp), []byte("ANIM\x00\x00\x00\x00")...)
	binary.LittleEndian.PutUint32(animated[4:8], uint32(len(animated)-8))
	if _, err := s.Put(ctx, assetTenant, bytes.NewReader(animated), ""); !errors.Is(err, ErrUnsupportedMIME) {
		t.Fatal(err)
	}
}

func TestImmutableConcurrentUpload(t *testing.T) {
	s, dir := testFiles(t)
	data := encodedImage(t, MaxDimension, "png")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	ctx := t.Context()
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			m, err := s.Put(ctx, assetTenant, bytes.NewReader(data), "")
			if err == nil && m.SHA256 != hash {
				err = ErrHashMismatch
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	ref := "as:" + assetTenant + ":" + hash
	if err := s.Verify(ctx, assetTenant, ref, hash); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, strings.Repeat("b", 32), ref, hash); !errors.Is(err, ErrInvalidAssetRef) {
		t.Fatal(err)
	}
	checkTampered(t, s, dir, data, hash)
}
func checkTampered(t *testing.T, s *FileStore, dir string, data []byte, hash string) {
	t.Helper()
	ctx := t.Context()
	ref := "as:" + assetTenant + ":" + hash
	path := filepath.Join(dir, assetTenant, "assets", hash[:2], hash[2:4], hash)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(ctx, assetTenant, ref, hash); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(data)
	corrupt[0] ^= 1
	for _, replacement := range [][]byte{corrupt, corrupt[:1], nil} {
		if replacement == nil {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(dir, "missing"), path); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(path, replacement, 0600); err != nil {
			t.Fatal(err)
		}
		if f, _, err := s.Open(ctx, assetTenant, hash); f != nil || !errors.Is(err, ErrAssetTampered) {
			t.Fatal("served altered asset", err)
		}
		if _, err := s.Put(ctx, assetTenant, bytes.NewReader(data), ""); !errors.Is(err, ErrAssetTampered) {
			t.Fatal("overwrote altered asset", err)
		}
	}
	assertNoTemps(t, dir)
}

func assertNoTemps(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(filepath.Join(dir, ".tmp")); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestInvalidUploads(t *testing.T) {
	s, dir := testFiles(t)
	data := encodedImage(t, 3, "png")
	animated := bytes.Clone(data)
	copy(animated[37:41], "acTL")
	for _, tc := range []struct {
		source io.Reader
		hash   string
		want   error
	}{
		{bytes.NewReader(data), "bad", ErrInvalidAssetRef},
		{bytes.NewReader(data), strings.Repeat("0", 64), ErrHashMismatch},
		{bytes.NewReader(data[:4]), "", ErrInvalidImage},
		{bytes.NewReader(data[:12]), "", ErrInvalidImage},
		{bytes.NewReader(data[:len(data)-2]), "", ErrInvalidImage},
		{bytes.NewReader(append(bytes.Clone(data), 0)), "", ErrInvalidImage},
		{bytes.NewReader(animated), "", ErrUnsupportedMIME},
		{strings.NewReader("GIF89a-invalid"), "", ErrUnsupportedMIME},
		{bytes.NewReader(encodedImage(t, MaxDimension+1, "png")), "", ErrDimensionsExceeded},
		{bytes.NewReader(make([]byte, MaxContentBytes+1)), "", ErrTooLarge},
		{iotest.ErrReader(io.ErrUnexpectedEOF), "", io.ErrUnexpectedEOF},
	} {
		if _, err := s.Put(t.Context(), assetTenant, tc.source, tc.hash); !errors.Is(err, tc.want) {
			t.Errorf("want %v got %v", tc.want, err)
		}
	}
	assertNoTemps(t, dir)
}

func TestAssetQueueCancellation(t *testing.T) {
	s, dir := testFiles(t)
	for range cap(s.decodeSlots) {
		s.decodeSlots <- struct{}{}
	}
	hash := strings.Repeat("a", 64)
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		if errors.Is(want, context.Canceled) {
			cancel()
		}
		_, putErr := s.Put(ctx, assetTenant, bytes.NewReader(nil), "")
		verifyErr := s.Verify(ctx, assetTenant, "as:"+assetTenant+":"+hash, hash)
		_, _, openErr := s.Open(ctx, assetTenant, hash)
		cancel()
		if !errors.Is(putErr, want) || !errors.Is(verifyErr, want) || !errors.Is(openErr, want) {
			t.Fatal(putErr, verifyErr, openErr)
		}
	}
	assertNoTemps(t, dir)
}

func TestAssetRootAndReferences(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, ".tmp")); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{" ", dir} {
		if s, err := NewFileStore(root); err == nil || s != nil {
			t.Fatal(root)
		}
	}
	s, _ := testFiles(t)
	hash := strings.Repeat("a", 64)
	for _, bad := range []string{"../", strings.ToUpper(hash), strings.Repeat("g", 64)} {
		if _, _, err := ParseAssetRef("as:" + assetTenant + ":" + bad); !errors.Is(err, ErrInvalidAssetRef) {
			t.Fatal(err)
		}
		if _, _, err := s.Open(t.Context(), assetTenant, bad); !errors.Is(err, ErrInvalidAssetRef) {
			t.Fatal(err)
		}
	}
	if _, err := s.Put(t.Context(), "../", strings.NewReader(""), ""); !errors.Is(err, ErrInvalidAssetRef) {
		t.Fatal(err)
	}
	if _, _, err := s.Open(t.Context(), assetTenant, hash); !errors.Is(err, ErrAssetNotFound) {
		t.Fatal(err)
	}
}

func TestAssetStorageFailures(t *testing.T) {
	ctx := t.Context()
	data := encodedImage(t, 4, "png")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	var absent *FileStore
	if err := absent.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := absent.Open(ctx, assetTenant, hash); err == nil {
		t.Error("missing store")
	}
	if err := absent.Verify(ctx, assetTenant, "", hash); err == nil {
		t.Error("missing store")
	}
	s, dir := testFiles(t)
	if _, err := s.Put(ctx, assetTenant, nil, ""); err == nil {
		t.Fatal("nil reader")
	}
	blocked := filepath.Join(dir, assetTenant)
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(blocked); err == nil {
		t.Fatal("file as root")
	}
	if _, err := s.Put(ctx, assetTenant, bytes.NewReader(data), ""); err == nil {
		t.Fatal("file as tenant directory")
	}
	if _, _, err := s.Open(ctx, assetTenant, hash); !errors.Is(err, ErrAssetTampered) {
		t.Fatal(err)
	}
	assertNoTemps(t, dir)
	if err := os.Remove(filepath.Join(dir, ".tmp")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(ctx, assetTenant, bytes.NewReader(data), ""); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".tmp"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(dir); err == nil {
		t.Fatal("file as temp directory")
	}
}

func TestTruncatedImageContainers(t *testing.T) {
	s, dir := testFiles(t)
	data := encodedImage(t, 4, "png")
	broken := bytes.Clone(data)
	broken[41] ^= 1 // corrupt IDAT after a valid image header
	for _, raw := range [][]byte{broken, data[:len(data)-12], data[:len(data)-9]} {
		if _, err := s.Put(t.Context(), assetTenant, bytes.NewReader(raw), ""); !errors.Is(err, ErrInvalidImage) {
			t.Fatal(err)
		}
	}
	assertNoTemps(t, dir)
	for _, raw := range []string{"RIFF", "RIFF\x05\x00\x00\x00WEBP", "RIFF\x05\x00\x00\x00WEBPx", "RIFF\x0c\x00\x00\x00WEBPVP8L\xff\xff\xff\xff"} {
		path := filepath.Join(dir, "bad.webp")
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		err = rejectAnimatedWebP(f, int64(len(raw)))
		if closeErr := f.Close(); closeErr != nil || !errors.Is(err, ErrInvalidImage) {
			t.Fatal(err, closeErr)
		}
	}
}
