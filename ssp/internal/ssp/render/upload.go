package render

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
)

// MaxUploadBytes is the largest creative file accepted by the SSP upload API.
const MaxUploadBytes = maxAssetBytes

var (
	// ErrUploadTooLarge means the file exceeds MaxUploadBytes.
	ErrUploadTooLarge = errors.New("asset_too_large")
	// ErrUploadUnsupported means the bytes are not a supported static image.
	ErrUploadUnsupported = errors.New("unsupported_asset")
	// ErrUploadInvalid means the payload cannot be indexed as an immutable asset.
	ErrUploadInvalid = errors.New("invalid_asset")
)

var uploadTenantPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// UploadResult is derived from the uploaded bytes rather than caller claims.
type UploadResult struct {
	AssetRef    string `json:"asset_ref"`
	AssetSHA256 string `json:"asset_sha256"`
	WidthPx     int    `json:"width_px"`
	HeightPx    int    `json:"height_px"`
	MIMEType    string `json:"mime_type"`
	SizeBytes   int    `json:"size_bytes"`
}

// Upload validates a PNG or JPEG image, derives its dimensions and digest, then
// stores it atomically in the same content-addressed layout consumed by Read.
// WebP and MP4 are intentionally not accepted here until their dimensions can
// be derived without trusting caller claims.
func (s *ReadStore) Upload(tenantHex string, payload []byte) (UploadResult, error) {
	if s == nil || !uploadTenantPattern.MatchString(tenantHex) {
		return UploadResult{}, ErrUploadInvalid
	}
	config, mime, err := decodeUpload(payload)
	if err != nil {
		return UploadResult{}, err
	}
	digest := sha256.Sum256(payload)
	sha := hex.EncodeToString(digest[:])
	directory := filepath.Join(s.root, tenantHex, "assets", sha[0:2], sha[2:4])
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return UploadResult{}, err
	}
	path := filepath.Join(directory, sha)
	result := UploadResult{AssetRef: "as:" + tenantHex + ":" + sha, AssetSHA256: sha,
		WidthPx: config.Width, HeightPx: config.Height, MIMEType: mime, SizeBytes: len(payload)}
	if info, statErr := os.Lstat(path); statErr == nil {
		if !info.Mode().IsRegular() {
			return UploadResult{}, ErrAssetTampered
		}
		existing, readErr := os.ReadFile(path)
		if readErr != nil || len(existing) != len(payload) || sha256.Sum256(existing) != digest {
			return UploadResult{}, ErrAssetTampered
		}
		return result, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return UploadResult{}, statErr
	}
	if err := publishUpload(directory, path, payload); err != nil {
		return UploadResult{}, err
	}
	return result, nil
}

func publishUpload(directory, path string, payload []byte) error {
	temp, err := os.CreateTemp(directory, ".upload-*")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	keep := true
	defer func() {
		if keep {
			if err := os.Remove(tempPath); err != nil && !errors.Is(err, os.ErrNotExist) {
				slog.Warn("remove upload temporary file", "error", err)
			}
		}
	}()
	if _, err = temp.Write(payload); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tempPath, 0o440)
	}
	if err == nil {
		err = os.Rename(tempPath, path)
	}
	if err != nil {
		return err
	}
	keep = false
	return nil
}

func decodeUpload(payload []byte) (image.Config, string, error) {
	if len(payload) == 0 {
		return image.Config{}, "", ErrUploadUnsupported
	}
	if len(payload) > MaxUploadBytes {
		return image.Config{}, "", ErrUploadTooLarge
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil {
		return image.Config{}, "", ErrUploadUnsupported
	}
	var mime string
	switch format {
	case "png":
		mime = "image/png"
	case "jpeg":
		mime = "image/jpeg"
	default:
		return image.Config{}, "", ErrUploadUnsupported
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > 4096 || config.Height > 4096 {
		return image.Config{}, "", ErrUploadInvalid
	}
	return config, mime, nil
}
