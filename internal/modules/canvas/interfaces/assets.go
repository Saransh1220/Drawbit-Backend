package interfaces

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) uploadPersonalAsset(w http.ResponseWriter, r *http.Request) {
	h.uploadAsset(w, r, "")
}

func (h *Handler) uploadTeamAsset(w http.ResponseWriter, r *http.Request) {
	h.uploadAsset(w, r, chi.URLParam(r, "workspace"))
}

func (h *Handler) getPersonalAsset(w http.ResponseWriter, r *http.Request) {
	h.getAsset(w, r, "")
}

func (h *Handler) getTeamAsset(w http.ResponseWriter, r *http.Request) {
	h.getAsset(w, r, chi.URLParam(r, "workspace"))
}

func (h *Handler) uploadAsset(w http.ResponseWriter, r *http.Request, workspaceID string) {
	r.Body = http.MaxBytesReader(w, r.Body, domain.MaxAssetBytes+1)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			response.Error(w, application.PayloadTooLarge(domain.MaxAssetBytes))
			return
		}
		response.Error(w, appErrors.NewBadRequest("Could not read asset payload"))
		return
	}
	width, _ := strconv.Atoi(r.Header.Get("X-Asset-Width"))
	height, _ := strconv.Atoi(r.Header.Get("X-Asset-Height"))
	asset, err := h.service.UploadAsset(
		r.Context(),
		owner(r),
		workspaceID,
		chi.URLParam(r, "id"),
		chi.URLParam(r, "fileId"),
		width,
		height,
		data,
	)
	if err != nil {
		h.failure(w, r, "asset_upload", err)
		return
	}
	response.OK(w, map[string]any{
		"asset": map[string]any{
			"fileId":   asset.FileID,
			"mimeType": asset.MimeType,
			"byteSize": asset.ByteSize,
			"width":    asset.Width,
			"height":   asset.Height,
		},
	})
}

func (h *Handler) getAsset(w http.ResponseWriter, r *http.Request, workspaceID string) {
	var asset domain.Asset
	var plaintext []byte
	var err error
	canvasID, fileID := chi.URLParam(r, "id"), chi.URLParam(r, "fileId")
	if version := chi.URLParam(r, "versionId"); version != "" {
		asset, plaintext, err = h.service.GetVersionAsset(r.Context(), owner(r), workspaceID, canvasID, version, fileID)
	} else {
		asset, plaintext, err = h.service.GetAsset(r.Context(), owner(r), workspaceID, canvasID, fileID)
	}
	if err != nil {
		h.failure(w, r, "asset_read", err)
		return
	}
	w.Header().Set("Content-Type", asset.MimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Length", strconv.Itoa(len(plaintext)))
	if asset.MimeType == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(plaintext)
}
