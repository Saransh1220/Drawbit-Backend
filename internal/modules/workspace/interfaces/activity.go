package interfaces

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/drawbit/backend/internal/modules/workspace/domain"
	api "github.com/drawbit/backend/pkg/errors"
	"github.com/drawbit/backend/pkg/response"
)

func readActivityCursor(r *http.Request) (domain.ActivityPosition, error) {
	var position domain.ActivityPosition
	if r.URL.RawQuery == "" {
		return position, nil
	}
	invalid := api.NewBadRequest("Invalid activity cursor")
	query, err := url.ParseQuery(r.URL.RawQuery)
	values := query["cursor"]
	if err != nil || len(query) != 1 || len(values) != 1 || len(values[0]) > 400 {
		return position, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(values[0])
	date, id, found := strings.Cut(string(raw), "|")
	if err != nil || !found || id == "" || !utf8.ValidString(id) || utf8.RuneCountInString(id) > 64 || strings.ContainsFunc(id, unicode.IsControl) {
		return position, invalid
	}
	when, err := time.Parse(time.RFC3339Nano, date)
	if err != nil || when.Year() < 1 {
		return position, invalid
	}
	return domain.ActivityPosition{Time: &when, ID: id}, nil
}

func (h *Handler) activity(w http.ResponseWriter, r *http.Request) {
	position, err := readActivityCursor(r)
	if err != nil {
		response.Error(w, err)
		return
	}
	items, err := h.service.Activities(r.Context(), actor(r), workspace(r), position, pageSize+1)
	writePage(w, items, func(item domain.Activity) string {
		return base64.RawURLEncoding.EncodeToString([]byte(item.Position.Time.UTC().Format(time.RFC3339Nano) + "|" + item.ID))
	}, err)
}
