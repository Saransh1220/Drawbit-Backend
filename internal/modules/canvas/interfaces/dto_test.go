package interfaces

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	appErrors "github.com/drawbit/backend/pkg/errors"
	"github.com/google/uuid"
)

func TestCanvasRequestJSONBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, media, body string
		code              int
	}{
		{"valid", "application/json; charset=utf-8", `{"expectedRevision":1,"payload":{}}`, 0},
		{"missing content type", "", `{}`, 415},
		{"unsupported content type", "text/plain", `{}`, 415},
		{"unknown server field", "application/json", `{"updatedBy":"actor"}`, 400},
		{"second value", "application/json", `{} {}`, 400},
		{"non-object", "application/json", `[]`, 400},
		{"broken utf-8", "application/json", "{\"mutationId\":\"" + string([]byte{0xff}) + "\"}", 400},
		{"revision not an integer", "application/json", `{"expectedRevision":1.5}`, 400},
		{"oversize body", "application/json", strings.Repeat(" ", 1_300_001), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.media)
			var body saveBody
			err := decodeBody(httptest.NewRecorder(), r, &body)
			if tc.code == 0 {
				if err != nil || body.ExpectedRevision != 1 {
					t.Fatalf("%+v %v", body, err)
				}
				return
			}
			var apiError *appErrors.AppError
			if !errors.As(err, &apiError) || apiError.HTTPStatus != tc.code {
				t.Fatalf("unexpected error %v", err)
			}
		})
	}
}

func TestPersonalListCursorIsScopedAndPreservesPrecision(t *testing.T) {
	now := time.Date(2026, 12, 2, 1, 30, 0, 0, time.UTC)
	r := httptest.NewRequest("GET", "/?filter=recent&q=+Alpha+&limit=1", nil)
	query, cursor, err := parsePage(r, "owner", now)
	if err != nil || query.Limit != 1 || query.Search != "Alpha" ||
		query.RecentSince == nil || !query.RecentSince.Equal(now.Add(-72*time.Hour)) {
		t.Fatalf("query did not apply defaults: %+v %v", query, err)
	}
	cursor.ID = uuid.NewString()
	cursor.Time = now.Add(-1234567 * time.Microsecond)
	raw, err := json.Marshal(cursor)
	if err != nil {
		t.Fatal(err)
	}
	encoded := url.QueryEscape(base64.RawURLEncoding.EncodeToString(raw))
	r = httptest.NewRequest("GET", "/?filter=recent&q=Alpha&cursor="+encoded, nil)
	next, _, err := parsePage(r, "owner", now.Add(time.Minute))
	if err != nil || next.Before == nil || !next.Before.UpdatedAt.Equal(cursor.Time) || next.Before.ID != cursor.ID ||
		next.RecentSince == nil || !next.RecentSince.Equal(*cursor.RecentSince) {
		t.Fatalf("cursor did not round trip: %+v %v", next, err)
	}
	if _, _, err := parsePage(r, "other", now); err == nil {
		t.Fatal("cursor crossed an account boundary")
	}
	for _, q := range []string{
		"limit=0", "limit=101", "filter=workspace", "q=%00", "cursor=bogus", "cursor=%zz", "limit=1&limit=2",
		"q=other&filter=recent&cursor=" + encoded, "q=Alpha&filter=all&cursor=" + encoded,
	} {
		r = httptest.NewRequest("GET", "/?"+q, nil)
		if _, _, err := parsePage(r, "owner", now); err == nil {
			t.Fatalf("accepted %s", q)
		}
	}
}
