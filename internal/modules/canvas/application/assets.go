package application

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/drawbit/backend/internal/modules/canvas/domain"
	"github.com/drawbit/backend/internal/shared/crypto"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

var (
	svgEventAttrPattern    = regexp.MustCompile(`(?i)\bon[a-z]+\s*=`)
	svgDangerousTagPattern = regexp.MustCompile(`(?i)<\s*(script|foreignobject|iframe|object|embed)\b`)
	svgDangerousURIPattern = regexp.MustCompile(`(?i)(javascript:|vbscript:|data\s*:\s*text/html)`)
)

func assetAAD(keyID, canvasID, fileID string) []byte {
	data, _ := json.Marshal([]any{crypto.Format, keyID, "asset", canvasID, fileID})
	return data
}

const maxAssetDimension = 4096
const maxAssetPixels = 8_000_000

func allowedAssetSize(width, height int) bool {
	return width > 0 && height > 0 && width <= maxAssetDimension &&
		height <= maxAssetDimension && width*height <= maxAssetPixels
}

func ValidateAssetPayload(fileID string, data []byte) (string, error) {
	mime, _, _, err := inspectAsset(fileID, data)
	return mime, err
}

func inspectAsset(fileID string, data []byte) (string, int, int, error) {
	if !domain.IsValidFileID(fileID) || len(data) == 0 {
		return "", 0, 0, Validation("Image data and a SHA-256 file ID are required")
	}
	if len(data) > domain.MaxAssetBytes {
		return "", 0, 0, PayloadTooLarge(domain.MaxAssetBytes)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != fileID {
		return "", 0, 0, Validation("Asset content digest does not match fileId")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err == nil {
		if !allowedAssetSize(cfg.Width, cfg.Height) {
			return "", 0, 0, Validation("Image dimensions exceed the limit")
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			return "", 0, 0, Validation("Image data is incomplete or invalid")
		}
		return "image/" + format, cfg.Width, cfg.Height, nil
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
		width, height, err := inspectSVG(data)
		return "image/svg+xml", width, height, err
	}
	return "", 0, 0, &appErrors.AppError{
		Code: "UNSUPPORTED_MEDIA_TYPE", Message: "Use a valid PNG, JPEG, WebP, GIF, or SVG image",
		HTTPStatus: http.StatusUnsupportedMediaType,
	}
}

func inspectSVG(data []byte) (int, int, error) {
	invalid := Validation("SVG must be a bounded, self-contained image")
	if svgDangerousTagPattern.Match(data) || svgEventAttrPattern.Match(data) || svgDangerousURIPattern.Match(data) {
		return 0, 0, invalid
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	var depth, nodes, width, height int
	var root bool
	var localURL = regexp.MustCompile(`(?i)^url\(\s*#[a-z0-9_.:-]+\s*\)$`)
	const namespace = "http://www.w3.org/2000/svg"
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, 0, invalid
		}
		switch item := token.(type) {
		case xml.Directive:
			return 0, 0, invalid
		case xml.ProcInst:
			if root || item.Target != "xml" {
				return 0, 0, invalid
			}
		case xml.StartElement:
			if item.Name.Space != namespace && item.Name.Space != "" {
				return 0, 0, invalid
			}
			switch item.Name.Local {
			case "svg", "g", "defs", "symbol", "use", "path", "rect", "circle", "ellipse", "line",
				"polyline", "polygon", "text", "tspan", "title", "desc", "linearGradient", "radialGradient",
				"stop", "clipPath", "mask", "pattern":
			default:
				return 0, 0, invalid
			}
			for _, attr := range item.Attr {
				name := strings.ToLower(attr.Name.Local)
				value := strings.TrimSpace(attr.Value)
				if strings.HasPrefix(name, "on") || name == "style" ||
					((name == "href" || name == "src") && !strings.HasPrefix(value, "#")) ||
					(strings.Contains(strings.ToLower(value), "url(") && !localURL.MatchString(value)) {
					return 0, 0, invalid
				}
			}
			if depth == 0 {
				if root || item.Name.Local != "svg" {
					return 0, 0, invalid
				}
				root = true
				width, height = svgSize(item.Attr)
			}
			nodes++
			depth++
			if depth > 64 || nodes > 5000 {
				return 0, 0, invalid
			}
		case xml.EndElement:
			depth--
		}
	}
	if !root || !allowedAssetSize(width, height) {
		return 0, 0, invalid
	}
	return width, height, nil
}

func svgSize(attrs []xml.Attr) (int, int) {
	var width, height, viewWidth, viewHeight float64
	number := func(s string) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(s), "px"), 64)
		if math.IsNaN(v) || math.IsInf(v, 0) || v > maxAssetDimension {
			return maxAssetDimension + 1
		}
		return v
	}
	for _, attr := range attrs {
		switch attr.Name.Local {
		case "width":
			width = number(attr.Value)
		case "height":
			height = number(attr.Value)
		case "viewBox":
			fields := strings.Fields(strings.ReplaceAll(attr.Value, ",", " "))
			if len(fields) == 4 {
				viewWidth, viewHeight = number(fields[2]), number(fields[3])
			}
		}
	}
	if width <= 0 {
		width = viewWidth
	}
	if height <= 0 {
		height = viewHeight
	}
	if width == 0 && height == 0 {
		return 240, 240
	}
	return int(math.Ceil(width)), int(math.Ceil(height))
}

func sceneAssetIDs(payload []byte) ([]string, error) {
	var scene struct {
		Elements []struct {
			Type   string `json:"type"`
			FileID string `json:"fileId"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(payload, &scene); err != nil {
		return nil, Validation("Invalid scene images")
	}
	var ids []string
	seen := make(map[string]bool)
	for _, element := range scene.Elements {
		if element.Type != "image" {
			continue
		}
		if !domain.IsValidFileID(element.FileID) {
			return nil, Validation("Every image needs a valid file ID")
		}
		if !seen[element.FileID] {
			ids = append(ids, element.FileID)
			seen[element.FileID] = true
		}
	}
	if len(ids) > domain.MaxAssetsPerCanvas {
		return nil, Validation("Canvas has reached the maximum number of images")
	}
	return ids, nil
}

func requireCanvasAssets(ctx context.Context, tx Transaction, canvasID string, payload []byte) error {
	ids, err := sceneAssetIDs(payload)
	if err != nil || len(ids) == 0 {
		return err
	}
	present, err := tx.HasCanvasAssets(ctx, canvasID, ids)
	if err != nil {
		return err
	}
	if !present {
		return &appErrors.AppError{Code: "CANVAS_ASSET_MISSING", Message: "Upload the canvas images before saving", HTTPStatus: http.StatusFailedDependency}
	}
	return nil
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
	mimeType, width, height, err := inspectAsset(fileID, data)
	if err != nil {
		return domain.Asset{}, err
	}

	allowed, err := s.canReadAsset(ctx, actor, workspaceID, canvasID)
	if err != nil {
		return domain.Asset{}, err
	}
	if !allowed {
		return domain.Asset{}, appErrors.NewNotFound("Canvas")
	}

	keyID := s.keys.ActiveID()
	storageKey := fmt.Sprintf("canvases/%s/assets/%s/%s", canvasID, fileID, uuid.NewString())
	if err := s.repo.StageAssetObject(ctx, storageKey); err != nil {
		return domain.Asset{}, err
	}
	var asset domain.Asset
	err = s.repo.TransactAsset(ctx, func(tx AssetTransaction) error {
		if err := lockAssetCanvas(ctx, tx, actor, workspaceID, canvasID); err != nil {
			return err
		}
		existing, err := tx.ReadAsset(ctx, canvasID, fileID)
		if err == nil {
			asset = existing
			return nil
		}
		if !errors.Is(err, ErrMissing) {
			return err
		}
		count, err := tx.CountCanvasAssets(ctx, canvasID)
		if err != nil {
			return err
		}
		if count >= domain.MaxAssetsPerCanvas {
			return Validation("Canvas has reached the maximum number of image assets")
		}
		if s.store == nil {
			return &appErrors.AppError{Code: "ASSET_STORAGE_UNAVAILABLE", Message: "Image storage is unavailable", HTTPStatus: http.StatusServiceUnavailable}
		}
		sealed, err := s.keys.Seal(assetAAD(keyID, canvasID, fileID), data)
		if err != nil {
			return err
		}
		if err := s.store.PutObject(ctx, storageKey, []byte(sealed), "application/octet-stream"); err != nil {
			return err
		}
		asset = domain.Asset{
			CanvasID: canvasID, FileID: fileID, MimeType: mimeType, ByteSize: len(data),
			Width: width, Height: height, StorageKey: storageKey, KeyID: keyID,
		}
		return tx.PublishAsset(ctx, asset)
	})
	return asset, err
}

func lockAssetCanvas(ctx context.Context, tx Transaction, actor, workspaceID, canvasID string) error {
	if workspaceID == "" {
		user, err := tx.LockAccount(ctx, actor)
		if errors.Is(err, ErrMissing) || (err == nil && (user == nil || user.IsAnonymous)) {
			return appErrors.NewNotFound("Canvas")
		}
		if err != nil {
			return err
		}
		if !domain.CanUsePersonalCloud(user) {
			return &appErrors.AppError{Code: "PLUS_REQUIRED", Message: "Image uploads require an active Plus plan", HTTPStatus: http.StatusPaymentRequired}
		}
		_, err = tx.LockDrawing(ctx, actor, canvasID)
		if errors.Is(err, ErrMissing) {
			return appErrors.NewNotFound("Canvas")
		}
		return err
	}
	owner, _, err := authorizeTeamEdit(ctx, tx, actor, workspaceID)
	if err != nil {
		return err
	}
	canvas, err := tx.LockTeamDrawing(ctx, owner, workspaceID, canvasID)
	if errors.Is(err, ErrMissing) {
		return appErrors.NewNotFound("Canvas")
	}
	if err != nil {
		return err
	}
	visibility, err := tx.LockTeamFolder(ctx, workspaceID, *canvas.FolderID)
	if errors.Is(err, ErrMissing) || (err == nil && actor != owner && effectiveTeamVisibility(canvas.Visibility, canvas.FolderVisibility, visibility) != "public") {
		return appErrors.NewNotFound("Canvas")
	}
	return err
}

func (s *Service) canReadAsset(ctx context.Context, actor, workspaceID, canvasID string) (bool, error) {
	if workspaceID == "" {
		return s.repo.CanAccessPersonalAsset(ctx, actor, canvasID)
	}
	return s.repo.CanReadTeamAsset(ctx, actor, workspaceID, canvasID)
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

	allowed, err := s.canReadAsset(ctx, actor, workspaceID, canvasID)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	if !allowed && workspaceID != "" {
		// A private viewer may read only images in the current authorized scene.
		_, payload, err := s.OpenTeam(ctx, actor, workspaceID, canvasID)
		if err != nil {
			return domain.Asset{}, nil, err
		}
		ids, err := sceneAssetIDs(payload)
		if err != nil {
			return domain.Asset{}, nil, err
		}
		for _, id := range ids {
			if id == fileID {
				return s.openAsset(ctx, canvasID, fileID)
			}
		}
	}
	if !allowed {
		return domain.Asset{}, nil, appErrors.NewNotFound("Asset")
	}

	return s.openAsset(ctx, canvasID, fileID)
}

func (s *Service) GetVersionAsset(ctx context.Context, actor, workspace, canvasID, versionID, fileID string) (domain.Asset, []byte, error) {
	if !domain.IsValidFileID(fileID) {
		return domain.Asset{}, nil, appErrors.NewNotFound("Image")
	}
	_, payload, err := s.ScopedPreviewVersion(ctx, actor, workspace, canvasID, versionID)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	ids, err := sceneAssetIDs(payload)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	for _, id := range ids {
		if id == fileID {
			return s.openAsset(ctx, canvasID, fileID)
		}
	}
	return domain.Asset{}, nil, appErrors.NewNotFound("Image")
}

func (s *Service) openAsset(ctx context.Context, canvasID, fileID string) (domain.Asset, []byte, error) {
	asset, err := s.repo.ReadAsset(ctx, canvasID, fileID)
	if errors.Is(err, ErrMissing) {
		return domain.Asset{}, nil, appErrors.NewNotFound("Asset")
	}
	if err != nil {
		return domain.Asset{}, nil, err
	}

	ciphertext := asset.Ciphertext
	if asset.StorageKey != "" {
		if s.store == nil {
			return domain.Asset{}, nil, &appErrors.AppError{
				Code:       "ASSET_STORAGE_UNAVAILABLE",
				Message:    "Object storage (R2) is not configured",
				HTTPStatus: http.StatusServiceUnavailable,
			}
		}
		raw, err := s.store.GetObject(ctx, asset.StorageKey)
		if err != nil {
			return domain.Asset{}, nil, err
		}
		ciphertext = string(raw)
	}

	plaintext, err := s.keys.Open(asset.KeyID, ciphertext, assetAAD(asset.KeyID, canvasID, fileID), domain.MaxAssetBytes)
	if err != nil {
		return domain.Asset{}, nil, err
	}
	return asset, plaintext, nil
}
