package interfaces

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	auth "github.com/drawbit/backend/internal/modules/auth/interfaces"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
)

func (h *Handler) syncCheckout(w http.ResponseWriter, r *http.Request) {
	var body *struct {
		CheckoutID     string `json:"checkoutSessionId"`
		SubscriptionID string `json:"subscriptionId"`
	}
	w.Header().Set("Cache-Control", "no-store")
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body == nil ||
		!errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		response.Error(w, appErrors.NewBadRequest("Invalid checkout sync request."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	userID, _ := ctx.Value(auth.ContextKeyUserID).(string)
	state, err := h.sync.Sync(ctx, userID, body.CheckoutID, body.SubscriptionID, time.Now())
	if err != nil {
		response.Error(w, err)
		return
	}
	response.OK(w, map[string]domain.CheckoutState{"state": state})
}
