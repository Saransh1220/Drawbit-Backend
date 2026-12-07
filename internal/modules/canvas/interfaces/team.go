package interfaces

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/drawbit/backend/internal/modules/canvas/application"
	"github.com/drawbit/backend/internal/modules/canvas/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

func (h *Handler) teamCreate(w http.ResponseWriter, r *http.Request) {
	var body createBody
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	meta, err := h.service.CreateTeam(r.Context(), owner(r), chi.URLParam(r, "workspace"), application.CreateCommand{
		CanvasID: body.ID, Title: body.Title, WorkspaceID: body.WorkspaceID, FolderID: body.FolderID,
		Mutation: application.Mutation{ID: body.MutationID, ClientID: body.ClientID, Payload: body.Payload},
	})
	if err != nil {
		h.failure(w, r, "team_create", err)
		return
	}
	response.JSON(w, http.StatusCreated, map[string]any{"canvas": toTeamCanvas(meta)})
}

func (h *Handler) teamSave(w http.ResponseWriter, r *http.Request) {
	var body saveBody
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	meta, err := h.service.SaveTeam(r.Context(), owner(r), chi.URLParam(r, "workspace"), application.SaveCommand{
		CanvasID: chi.URLParam(r, "id"), ExpectedRevision: body.ExpectedRevision,
		Mutation: application.Mutation{ID: body.MutationID, ClientID: body.ClientID, Payload: body.Payload},
	})
	if err != nil {
		h.failure(w, r, "team_save", err)
		return
	}
	h.live.publish(requestLiveScope(r), nil, liveEvent{Type: "changed"})
	response.OK(w, map[string]any{"canvas": toTeamCanvas(meta)})
}

func toTeamCanvas(meta domain.TeamMetadata) canvasDTO {
	out := toCanvas(meta.Metadata)
	out.WorkspaceID, out.FolderID, out.Visibility = &meta.WorkspaceID, &meta.FolderID, meta.Visibility
	return out
}

func toScopedCanvas(drawing domain.Drawing) canvasDTO {
	if drawing.WorkspaceID == nil {
		return toCanvas(drawing.Metadata)
	}
	return toTeamCanvas(domain.TeamMetadata{Metadata: drawing.Metadata, WorkspaceID: *drawing.WorkspaceID,
		FolderID: *drawing.FolderID, Visibility: drawing.Visibility})
}

func (h *Handler) teamOpen(w http.ResponseWriter, r *http.Request) {
	meta, payload, err := h.service.OpenTeam(r.Context(), owner(r), chi.URLParam(r, "workspace"), chi.URLParam(r, "id"))
	if err != nil {
		h.failure(w, r, "team_open", err)
		return
	}
	response.OK(w, map[string]any{"canvas": toTeamCanvas(meta), "payload": payload})
}

func (h *Handler) teamList(w http.ResponseWriter, r *http.Request) {
	h.teamPage(w, r, false)
}

func (h *Handler) teamTrash(w http.ResponseWriter, r *http.Request) {
	h.teamPage(w, r, true)
}

func (h *Handler) teamPage(w http.ResponseWriter, r *http.Request, deleted bool) {
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(params["folder"]) > 1 {
		response.Error(w, api.NewBadRequest("Invalid team canvas list parameters"))
		return
	}
	workspace, folder := chi.URLParam(r, "workspace"), params.Get("folder")
	scope := "team:" + owner(r) + ":" + workspace + ":" + folder
	if deleted {
		scope = "trash:" + scope
	}
	query, cursor, err := parsePage(r, scope, time.Now().UTC())
	if err != nil {
		response.Error(w, err)
		return
	}
	query.Deleted = deleted
	items, err := h.service.ListTeam(r.Context(), owner(r), workspace, folder, query)
	if err != nil {
		h.failure(w, r, "team_list", err)
		return
	}
	writeCanvasPage(w, items, query.Limit, cursor, func(item domain.TeamMetadata) (canvasDTO, time.Time) {
		return toTeamCanvas(item), item.UpdatedAt
	})
}

func writeCanvasPage[T any](w http.ResponseWriter, items []T, limit int, cursor pageCursor, convert func(T) (canvasDTO, time.Time)) {
	var next *string
	if len(items) > limit {
		items = items[:limit]
		last, updated := convert(items[limit-1])
		cursor.Time, cursor.ID = updated.UTC(), last.ID
		raw, _ := json.Marshal(cursor)
		encoded := base64.RawURLEncoding.EncodeToString(raw)
		next = &encoded
	}
	out := make([]canvasDTO, len(items))
	for i, item := range items {
		out[i], _ = convert(item)
	}
	response.OK(w, map[string]any{"items": out, "nextCursor": next})
}

func (h *Handler) teamMove(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ExpectedRevision   int64  `json:"expectedRevision"`
		MutationID         string `json:"mutationId"`
		FolderID           string `json:"folderId"`
		ExpectedVisibility string `json:"expectedVisibility"`
	}
	if err := decodeBody(w, r, &body); err != nil {
		response.Error(w, err)
		return
	}
	cmd := application.MoveCommand{
		RevisionCommand: application.RevisionCommand{CanvasID: chi.URLParam(r, "id"), ExpectedRevision: body.ExpectedRevision, MutationID: body.MutationID},
		FolderID:        body.FolderID, ExpectedVisibility: body.ExpectedVisibility,
	}
	drawing, err := h.service.MoveTeam(r.Context(), owner(r), chi.URLParam(r, "workspace"), cmd)
	if err != nil {
		h.failure(w, r, "team_move", err)
		return
	}
	response.OK(w, map[string]any{"canvas": toScopedCanvas(drawing)})
}
