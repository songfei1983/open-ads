package control

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
)

// CreativeAssetUploader validates and stores raw creative bytes. The render
// store implements it by deriving the digest and pixel dimensions from the
// uploaded file rather than trusting caller-supplied metadata.
type CreativeAssetUploader interface {
	Upload(tenantHex string, payload []byte) (render.UploadResult, error)
}

// AdminOption configures optional administration capabilities.
type AdminOption func(*handler)

// WithCreativeAssetUploader enables POST /admin/v1/creative-assets for one
// tenant. tenantHex is the tenant UUID without hyphens.
func WithCreativeAssetUploader(uploader CreativeAssetUploader, tenantHex string) AdminOption {
	return func(h *handler) {
		h.assetUploader = uploader
		h.assetTenant = tenantHex
	}
}

func (h *handler) handleCreativeAssetUpload(w http.ResponseWriter, r *http.Request) {
	if h.assetUploader == nil || h.assetTenant == "" {
		writeAPIError(w, http.StatusServiceUnavailable, CodeInternal, "creative asset upload is not configured")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, render.MaxUploadBytes+1<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		writeAPIError(w, http.StatusBadRequest, CodeInvalidRequest, "multipart form with a file field is required")
		return
	}
	if r.MultipartForm != nil {
		defer func(ctx context.Context) {
			if err := r.MultipartForm.RemoveAll(); err != nil {
				h.logger.WarnContext(ctx, "remove SSP upload files failed", "error", err)
			}
		}(r.Context())
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, CodeInvalidRequest, "multipart file field is required")
		return
	}
	defer func(ctx context.Context) {
		if err := file.Close(); err != nil {
			h.logger.WarnContext(ctx, "close SSP upload failed", "error", err)
		}
	}(r.Context())
	payload, err := io.ReadAll(io.LimitReader(file, render.MaxUploadBytes+1))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, CodeInvalidRequest, "creative could not be read")
		return
	}
	if len(payload) > render.MaxUploadBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "asset_too_large", "creative exceeds the maximum asset size")
		return
	}
	result, err := h.assetUploader.Upload(h.assetTenant, payload)
	if err != nil {
		switch {
		case errors.Is(err, render.ErrUploadTooLarge):
			writeAPIError(w, http.StatusRequestEntityTooLarge, "asset_too_large", "creative exceeds the maximum asset size")
		case errors.Is(err, render.ErrUploadUnsupported):
			writeAPIError(w, http.StatusUnsupportedMediaType, CodeUnsupportedCreative, "only PNG and JPEG images are accepted by this upload endpoint")
		case errors.Is(err, render.ErrUploadInvalid):
			writeAPIError(w, http.StatusUnprocessableEntity, CodeInvalidRequest, "image dimensions must be between 1 and 4096 pixels")
		case errors.Is(err, render.ErrAssetTampered):
			writeAPIError(w, http.StatusConflict, "asset_conflict", "an existing asset with this digest failed integrity verification")
		default:
			h.logger.Error("creative asset upload failed", "error", err)
			writeAPIError(w, http.StatusInternalServerError, CodeInternal, "creative asset could not be stored")
		}
		return
	}
	writeJSON(w, http.StatusCreated, result)
}
