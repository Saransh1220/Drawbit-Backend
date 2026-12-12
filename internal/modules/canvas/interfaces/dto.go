package interfaces

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

type createBody struct {
	ID          string          `json:"id"`
	MutationID  string          `json:"mutationId"`
	ClientID    string          `json:"clientId"`
	Title       string          `json:"title"`
	WorkspaceID *string         `json:"workspaceId"`
	FolderID    *string         `json:"folderId"`
	Payload     json.RawMessage `json:"payload"`
}

type saveBody struct {
	StudioRoomID     string          `json:"studioRoomId"`
	ExpectedRevision int64           `json:"expectedRevision"`
	MutationID       string          `json:"mutationId"`
	ClientID         string          `json:"clientId"`
	Payload          json.RawMessage `json:"payload"`
}

type canvasDTO struct {
	ID             string  `json:"id"`
	UserID         string  `json:"userId"`
	CreatedBy      string  `json:"createdBy"`
	CreatedByName  *string `json:"createdByName,omitempty"`
	UpdatedByName  *string `json:"updatedByName,omitempty"`
	Title          string  `json:"title"`
	WorkspaceID    *string `json:"workspaceId"`
	FolderID       *string `json:"folderId"`
	Visibility     string  `json:"visibility"`
	EncryptionMode string  `json:"encryptionMode"`
	Revision       int64   `json:"revision"`
	CreatedAt      int64   `json:"createdAt"`
	UpdatedAt      int64   `json:"updatedAt"`
}

func toCanvas(m domain.Metadata) canvasDTO {
	return canvasDTO{
		ID: m.ID, UserID: m.OwnerID, CreatedBy: m.CreatorID, Title: m.Title,
		CreatedByName: m.CreatorName, UpdatedByName: m.EditorName, Revision: m.Revision,
		CreatedAt: m.CreatedAt.UnixMilli(), UpdatedAt: m.UpdatedAt.UnixMilli(),
		Visibility: "private", EncryptionMode: "rest",
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, dst any) error {
	return decodeBoundedBody(w, r, dst, application.MaxRequestBytes)
}

func decodeBoundedBody(w http.ResponseWriter, r *http.Request, dst any, maxBytes int) error {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return &appErrors.AppError{Code: "UNSUPPORTED_MEDIA_TYPE", Message: "Expected application/json", HTTPStatus: http.StatusUnsupportedMediaType}
	}
	r.Body = http.MaxBytesReader(w, r.Body, int64(maxBytes))
	body, err := io.ReadAll(r.Body)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return application.PayloadTooLarge(maxBytes)
	}
	body = bytes.TrimSpace(body)
	if err != nil || len(body) == 0 || body[0] != '{' || !json.Valid(body) || !utf8.Valid(body) {
		return appErrors.NewBadRequest("Expected one valid UTF-8 JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return appErrors.NewBadRequest("Canvas request contains unsupported fields or values")
	}
	return nil
}

type pageCursor struct {
	Query       string     `json:"q"`
	Time        time.Time  `json:"t"`
	ID          string     `json:"id"`
	RecentSince *time.Time `json:"r,omitempty"`
}

func parsePage(r *http.Request, owner string, now time.Time) (domain.PageQuery, pageCursor, error) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(params["cursor"]) > 1 || len(params["limit"]) > 1 || len(params["q"]) > 1 || len(params["filter"]) > 1 {
		return domain.PageQuery{}, pageCursor{}, appErrors.NewBadRequest("Invalid canvas list parameters")
	}
	filter, search := params.Get("filter"), strings.TrimSpace(params.Get("q"))
	if filter == "" {
		filter = "all"
	}
	page := domain.PageQuery{Limit: 50, Search: search}
	if filter == "recent" {
		since := now.Add(-72 * time.Hour)
		page.RecentSince = &since
	}
	if value := params.Get("limit"); value != "" {
		page.Limit, err = strconv.Atoi(value)
	}
	if err != nil || page.Limit < 1 || page.Limit > 100 || (filter != "all" && filter != "recent") ||
		!utf8.ValidString(search) || utf8.RuneCountInString(search) > 100 || strings.ContainsRune(search, 0) {
		return page, pageCursor{}, appErrors.NewBadRequest("Invalid canvas list parameters")
	}
	query, _ := json.Marshal([]string{owner, filter, search})
	sum := sha256.Sum256(query)
	cursor := pageCursor{Query: base64.RawURLEncoding.EncodeToString(sum[:]), RecentSince: page.RecentSince}
	if value := params.Get("cursor"); value != "" {
		if len(value) > 400 {
			return page, cursor, appErrors.NewBadRequest("Invalid canvas list cursor")
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
		var decoded pageCursor
		if err != nil || json.Unmarshal(raw, &decoded) != nil || decoded.Query != cursor.Query ||
			decoded.Time.IsZero() || decoded.Time.After(now.Add(5*time.Minute)) || !application.UUID(decoded.ID) ||
			(decoded.RecentSince == nil) != (page.RecentSince == nil) ||
			(decoded.RecentSince != nil && (decoded.RecentSince.After(now.Add(-72*time.Hour+5*time.Minute)) || decoded.Time.Before(*decoded.RecentSince))) {
			return page, cursor, appErrors.NewBadRequest("Invalid canvas list cursor")
		}
		page.Before = &domain.Position{UpdatedAt: decoded.Time, ID: decoded.ID}
		page.RecentSince = decoded.RecentSince
		cursor.RecentSince = decoded.RecentSince
	}
	return page, cursor, nil
}
