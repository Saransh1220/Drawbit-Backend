package interfaces

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/modules/billing/application"
	"github.com/drawbit/backend/internal/modules/billing/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
)

const (
	webhookBodyLimit = 256 << 10
	webhookTolerance = 5 * time.Minute
)

type WebhookHandler struct {
	service *application.WebhookService
	key     []byte
	now     func() time.Time
}

func NewWebhookHandler(service *application.WebhookService, key []byte) *WebhookHandler {
	return &WebhookHandler{service: service, key: key, now: time.Now}
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if len(h.key) == 0 {
		writeWebhookError(w, http.StatusServiceUnavailable, "WEBHOOK_DISABLED", "Webhook delivery is unavailable.")
		return
	}
	now := h.now()
	id, stamp, signature, ok := webhookHeaders(r.Header, now)
	if !ok {
		response.Error(w, appErrors.NewUnauthorized("Invalid webhook signature."))
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookBodyLimit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeWebhookError(w, http.StatusRequestEntityTooLarge, "WEBHOOK_TOO_LARGE", "Webhook body is too large.")
			return
		}
		response.Error(w, appErrors.NewBadRequest("Could not read webhook payload."))
		return
	}
	if !verifyWebhookSignature(h.key, id, stamp, signature, body) {
		response.Error(w, appErrors.NewUnauthorized("Invalid webhook signature."))
		return
	}

	result, err := h.service.Handle(r.Context(), id, body, now)
	if errors.Is(err, application.ErrWebhookPayload) {
		response.Error(w, appErrors.NewBadRequest("Invalid webhook payload."))
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "Dodo webhook processing failed", "event_id", id, "error", err)
	}
	if err != nil || result == domain.WebhookUnresolved {
		writeWebhookError(w, http.StatusServiceUnavailable, "WEBHOOK_RETRY", "Webhook processing must be retried.")
		return
	}
	if result == domain.WebhookCollision {
		response.Error(w, appErrors.NewConflict("Webhook identifier was already used."))
		return
	}
	response.NoContent(w)
}

func webhookHeaders(headers http.Header, now time.Time) (id, stamp, signature string, ok bool) {
	ids, stamps := headers.Values("Webhook-Id"), headers.Values("Webhook-Timestamp")
	if len(ids) != 1 || len(stamps) != 1 {
		return "", "", "", false
	}
	id, stamp = ids[0], stamps[0]
	signature = strings.Join(headers.Values("Webhook-Signature"), " ")
	if len(id) == 0 || len(id) > 128 || len(stamp) > 12 || len(signature) == 0 || len(signature) > 4096 ||
		strings.ContainsAny(id, ". \t\r\n") {
		return "", "", "", false
	}
	seconds, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || strconv.FormatInt(seconds, 10) != stamp {
		return "", "", "", false
	}
	sentAt := time.Unix(seconds, 0)
	return id, stamp, signature, !sentAt.Before(now.Add(-webhookTolerance)) && !sentAt.After(now.Add(webhookTolerance))
}

func verifyWebhookSignature(key []byte, id, stamp, signatures string, body []byte) bool {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + stamp + "."))
	mac.Write(body)
	expected := mac.Sum(nil)
	for _, entry := range strings.Fields(signatures) {
		value, ok := strings.CutPrefix(entry, "v1,")
		if !ok {
			continue
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(value)
		if err == nil && hmac.Equal(decoded, expected) {
			return true
		}
	}
	return false
}

func writeWebhookError(w http.ResponseWriter, status int, code, message string) {
	response.Error(w, &appErrors.AppError{HTTPStatus: status, Code: code, Message: message})
}
