package interfaces

import (
	"net/http"

	"github.com/drawbit/backend/internal/modules/workspace/application"
	"github.com/drawbit/backend/internal/modules/workspace/domain"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

func writePage[T any](w http.ResponseWriter, items []T, id func(T) string, err error) {
	var next *string
	if len(items) > pageSize {
		last := id(items[pageSize-1])
		next = &last
		items = items[:pageSize]
	}
	reply(w, map[string]any{"items": items, "nextCursor": next}, err)
}
func (h *Handler) members(w http.ResponseWriter, r *http.Request) {
	c, err := cursor(r)
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.Members(r.Context(), actor(r), workspace(r), c, pageSize+1)
	writePage(w, items, func(item domain.Member) string { return item.ID }, err)
}
func (h *Handler) memberRole(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Role string `json:"role"`
	}
	if err := decode(w, r, &input); err != nil {
		response.Error(w, err)
		return
	}
	item, err := h.service.UpdateMember(r.Context(), actor(r), workspace(r), chi.URLParam(r, "member"), input.Role)
	reply(w, item, err)
}
func (h *Handler) memberRemove(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "member")
	err := h.service.RemoveMember(r.Context(), actor(r), workspace(r), id)
	reply(w, map[string]string{"id": id}, err)
}
func (h *Handler) leave(w http.ResponseWriter, r *http.Request) {
	id := workspace(r)
	err := h.service.Leave(r.Context(), actor(r), id)
	reply(w, map[string]string{"id": id}, err)
}
func (h *Handler) invites(w http.ResponseWriter, r *http.Request) {
	c, err := cursor(r)
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.Invites(r.Context(), actor(r), workspace(r), c, pageSize+1)
	writePage(w, items, func(item domain.Invite) string { return item.ID }, err)
}
func (h *Handler) inbox(w http.ResponseWriter, r *http.Request) {
	c, err := cursor(r)
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.Inbox(r.Context(), actor(r), c, pageSize+1)
	writePage(w, items, func(item domain.Invite) string { return item.ID }, err)
}
func (h *Handler) inviteCreate(w http.ResponseWriter, r *http.Request) {
	var input application.InviteInput
	if err := decode(w, r, &input); err != nil {
		response.Error(w, err)
		return
	}
	item, err := h.service.CreateInvite(r.Context(), actor(r), workspace(r), input)
	if err != nil {
		response.Error(w, err)
		return
	}
	response.Created(w, item)
}
func (h *Handler) inviteRevoke(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "invite")
	err := h.service.RevokeInvite(r.Context(), actor(r), workspace(r), id)
	reply(w, map[string]string{"id": id}, err)
}
func (h *Handler) accept(w http.ResponseWriter, r *http.Request) {
	item, err := h.service.Respond(r.Context(), actor(r), chi.URLParam(r, "invite"), true)
	reply(w, item, err)
}
func (h *Handler) decline(w http.ResponseWriter, r *http.Request) {
	item, err := h.service.Respond(r.Context(), actor(r), chi.URLParam(r, "invite"), false)
	reply(w, item, err)
}

func (h *Handler) inviteLink(w http.ResponseWriter, r *http.Request) {
	token, err := h.service.CreateInviteLink(r.Context(), actor(r), workspace(r), chi.URLParam(r, "invite"))
	reply(w, map[string]string{"token": token}, err)
}

func (h *Handler) acceptLink(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token string `json:"token"`
	}
	if err := decode(w, r, &input); err != nil {
		response.Error(w, err)
		return
	}
	item, err := h.service.AcceptInviteLink(r.Context(), actor(r), chi.URLParam(r, "invite"), input.Token)
	reply(w, item, err)
}
