package interfaces

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/billing/application"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
	"github.com/go-chi/chi/v5"
)

type Handler struct {
	service *application.Service
	webhook http.Handler
	sync    *application.CheckoutSync
}

func NewHandler(service *application.Service, webhook http.Handler, sync *application.CheckoutSync) *Handler {
	return &Handler{service: service, webhook: webhook, sync: sync}
}

func (h *Handler) RegisterRoutes(r chi.Router, requireAuth func(http.Handler) http.Handler) {
	r.Route("/billing", func(r chi.Router) {
		if h.webhook != nil {
			r.Method(http.MethodPost, "/webhook", h.webhook)
		}
		r.Group(func(r chi.Router) {
			r.Use(requireAuth)
			r.Post("/checkout", h.checkout)
			r.Post("/portal", h.portal)
			if h.sync != nil {
				r.Post("/sync", h.syncCheckout)
			}
		})
	})
}

func (h *Handler) checkout(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ReturnPath string `json:"returnPath"`
	}

	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&body)
	if (err != nil && !errors.Is(err, io.EOF)) ||
		(err == nil && !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF)) {
		response.Error(w, appErrors.NewBadRequest("Invalid checkout request."))
		return
	}
	userID, _ := r.Context().Value(auth.ContextKeyUserID).(string)
	checkoutURL, err := h.service.StartCheckout(r.Context(), userID, body.ReturnPath)
	if err != nil {
		response.Error(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.Created(w, map[string]string{"checkoutUrl": checkoutURL})
}

func (h *Handler) portal(w http.ResponseWriter, r *http.Request) {
	userID, _ := r.Context().Value(auth.ContextKeyUserID).(string)
	portalURL, err := h.service.OpenPortal(r.Context(), userID)
	if err != nil {
		response.Error(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response.OK(w, map[string]string{"portalUrl": portalURL})
}
