package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

var (
	svgEventAttrPattern   = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	svgDangerousTagPattern = regexp.MustCompile(`(?i)<\s*(script|foreignobject|iframe|object|embed)\b`)
	svgDangerousURIPattern = regexp.MustCompile(`(?i)(javascript:|vbscript:|data\s*:\s*text/html)`)
)

func assetAAD(keyID, canvasID, fileID string) []byte {
	data, _ := json.Marshal([]any{crypto.Format, keyID, "asset", canvasID, fileID})
	return data
}

func sniffAssetMimeType(data []byte) (string, bool) {
	if len(data) == 0 {
		return "", false
	}
	// PNG signature
	if len(data) >= 8 && bytes.Equal(data[:8], []byte{137, 80, 78, 71, 13, 10, 26, 10}) {
		return "image/png", true
	}
	// JPEG signature
	if len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF {
		return "image/jpeg", true
	}
	// GIF87a / GIF89a
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))) {
		return "image/gif", true
	}
	// WebP: RIFF....WEBP
	if len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")) {
		return "image/webp", true
	}
	// SVG XML check (trimmed UTF-8 starting with <svg or <?xml ... <svg)
	trimmed := strings.TrimSpace(string(data))
	lower := strings.ToLower(trimmed)
	if (strings.HasPrefix(lower, "<svg") || (strings.HasPrefix(lower, "<?xml") && strings.Contains(lower, "<svg"))) &&
		strings.Contains(lower, "</svg>") {
		return "image/svg+xml", true
	}
	return "", false
}

func ValidateAssetPayload(fileID string, data []byte) (string, error) {
	if !domain.IsValidFileID(fileID) {
		return "", Validation("fileId must be a 64-character lowercase SHA-256 hex digest")
	}
	if len(data) == 0 {
		return "", Validation("Asset payload must not be empty")
	}
	if len(data) > domain.MaxAssetBytes {
		return "", PayloadTooLarge(domain.MaxAssetBytes)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != fileID {
		return "", Validation("Asset content digest does not match fileId")
	}
	mimeType, ok := sniffAssetMimeType(data)
	if !ok || !domain.IsAllowedAssetMimeType(mimeType) {
		return "", &appErrors.AppError{
			Code:       "UNSUPPORTED_MEDIA_TYPE",
			Message:    "Asset must be a valid PNG, JPEG, WebP, GIF, or SVG image",
			HTTPStatus: http.StatusUnsupportedMediaType,
		}
	}
	if mimeType == "image/svg+xml" {
		if svgDangerousTagPattern.Match(data) || svgEventAttrPattern.Match(data) || svgDangerousURIPattern.Match(data) {
			return "", Validation("SVG asset contains disallowed active content")
		}
	}
	return mimeType, nil
}

func (s *Service) UploadAsset(
	ctx context.Context,
	actor, workspaceID, canvasID, fileID string,
	width, height int,
	data []byte,
) (domain.Asset, error) {
	if !UUID(canvasID) {
		return domain.Asset{}, appErrors.NewNotFound("Canvas")
	}
	if workspaceID != "" && !UUID(workspaceID) {
		return domain.Asset{}, appErrors.NewNotFound("Canvas")
	}
	mimeType, err := ValidateAssetPayload(fileID, data)
	if err != nil {
		return domain.Asset{}, err
	}

	var allowed bool
	if workspaceID == "" {
		allowed, err = s.repo.CanAccessPersonalAsset(ctx, actor, canvasID)
	} else {
		allowed, err = s.repo.CanWriteTeamAsset(ctx, actor, workspaceID, canvasID)
	}
	if err != nil {
		return domain.Asset{}, err
	}
	if !allowed {
		return domain.Asset{}, appErrors.NewNotFound("Canvas")
	}

	// Idempotent deduplication: if already stored for this canvas, return existing metadata.
	if existing, err := s.repo.ReadAsset(ctx, canvasID, fileID); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrMissing) {
		return domain.Asset{}, err
	}

	count, err := s.repo.CountCanvasAssets(ctx, canvasID)
	if err != nil {
		return domain.Asset{}, err
	}
	if count >= domain.MaxAssetsPerCanvas {
		return domain.Asset{}, Validation("Canvas has reached the maximum number of image assets")
	}

	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}

	keyID := s.keys.ActiveID()
	sealed, err := s.keys.Seal(assetAAD(keyID, canvasID, fileID), data)
	if err != nil {
		return domain.Asset{}, err
	}

	asset := domain.Asset{
		CanvasID:   canvasID,
		FileID:     fileID,
		MimeType:   mimeType,
		ByteSize:   len(data),
		Width:      width,
		Height:     height,
		Ciphertext: sealed,
		KeyID:      keyID,
	}
	if err := s.repo.UpsertAsset(ctx, asset); err != nil {
		return domain.Asset{}, err
	}
	return asset, nil
}

func (s *Service) GetAsset(
	ctx context.Context,
	actor, workspaceID, canvasID, fileID string,
) (domain.Asset, []byte, error) {
	if !UUID(canvasID) || !domain.IsValidFileID(fileID) {
		return domain.Asset{}, nil, appErrors.NewNotFound("Asset")
	}
	if workspaceID != "" && !UUID(workspaceID) {
		return domain.Asset{}, nil, appErrors.NewNotFound("Asset")
	}

	var allowed bool
	var err error
	if workspaceID == "" {
		allowed, err = s.repo.CanAccessPersonalAsset(ctx, actor, canvasID)
	} else {
		allowed, err = s.repo.CanReadTeamAsset(ctx, actor, workspaceID, canvasID)
	}
	if err != nil {
		return domain.Asset{}, nil, err
	}
	if !allowed {
		return domain.Asset{}, nil, appErrors.NewNotFound("Asset")
	}

	asset, err := s.repo.ReadAsset(ctx, canvasID, fileID)
	if errors.Is(err, ErrMissing) {
		return domain.Asset{}, nil, appErrors.NewNotFound("Asset")
	}
	if err != nil {
		return domain.Asset{}, nil, err
	}
	plaintext, err := s.keys.Open(asset.KeyID, asset.Ciphertext, assetAAD(asset.KeyID, canvasID, fileID), domain.MaxAssetBytes)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	return asset, plaintext, nil
}
