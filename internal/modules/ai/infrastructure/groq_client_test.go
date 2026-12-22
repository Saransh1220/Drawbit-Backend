package infrastructure

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

func testAudio(header []byte) []byte {
	buf := make([]byte, domain.MinAudioBytes+32)
	copy(buf, header)
	return buf
}

func TestGroqClientSendsServerOwnedMultipartFields(t *testing.T) {
	var gotAuth, gotModel, gotFormat, gotFilename, gotLang, gotPrompt, gotTemp string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		_, fh, err := r.FormFile("file")
		if err != nil {
			t.Fatalf("FormFile: %v", err)
		}
		gotFilename = fh.Filename
		gotModel = r.FormValue("model")
		gotFormat = r.FormValue("response_format")
		gotLang = r.FormValue("language")
		gotPrompt = r.FormValue("prompt")
		gotTemp = r.FormValue("temperature")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"  Draw\u0000 an auth flow  "}`))
	}))
	defer srv.Close()

	client := NewGroqClient(config.STTConfig{
		Enabled:    true,
		GroqAPIKey: "gsk_test_secret",
		Model:      "whisper-large-v3-turbo",
	}, WithGroqEndpoint(srv.URL))

	resp, err := client.Transcribe(context.Background(), domain.TranscribeRequest{
		Audio:    testAudio([]byte{0x1A, 0x45, 0xDF, 0xA3}),
		Format:   domain.AudioFormatWebM,
		Language: "en",
	})
	if err != nil {
		t.Fatalf("Transcribe failed: %v", err)
	}
	if gotAuth != "Bearer gsk_test_secret" {
		t.Fatalf("unexpected auth header: %q", gotAuth)
	}
	if gotFilename != "audio.webm" {
		t.Fatalf("expected server-owned filename audio.webm, got %q", gotFilename)
	}
	if gotModel != "whisper-large-v3-turbo" || gotFormat != "json" || gotTemp != "0" || gotLang != "en" || gotPrompt == "" {
		t.Fatalf("unexpected fields: model=%q format=%q temp=%q lang=%q promptLen=%d", gotModel, gotFormat, gotTemp, gotLang, len(gotPrompt))
	}
	if resp.Text != "Draw an auth flow" {
		t.Fatalf("unexpected transcript: %q", resp.Text)
	}
}

func TestGroqClientMapsQuotaTimeoutAndOversizedResponses(t *testing.T) {
	cases := []struct {
		name       string
		handler    http.HandlerFunc
		wantStatus int
		wantCode   string
		wantRetry  time.Duration
	}{
		{
			name: "429_bounded_retry_after",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "99999")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"rate limit"}}`))
			},
			wantStatus: http.StatusTooManyRequests,
			wantCode:   domain.CodeProviderQuota,
			wantRetry:  domain.MaxRetryAfterSeconds * time.Second,
		},
		{
			name: "500_sanitized_provider_error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`secret internal stack trace`))
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   domain.CodeProviderError,
		},
		{
			name: "oversized_response_rejected",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"text":"` + strings.Repeat("a", domain.MaxSTTProviderBodyBytes+10) + `"}`))
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   domain.CodeProviderInvalid,
		},
		{
			name: "redirect_refused",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "http://evil.example/steal")
				w.WriteHeader(http.StatusFound)
			},
			wantStatus: http.StatusBadGateway,
			wantCode:   domain.CodeProviderError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()

			client := NewGroqClient(config.STTConfig{
				Enabled:    true,
				GroqAPIKey: "gsk_test",
				Model:      "whisper-large-v3-turbo",
			}, WithGroqEndpoint(srv.URL))

			_, err := client.Transcribe(context.Background(), domain.TranscribeRequest{
				Audio:  testAudio([]byte{0x1A, 0x45, 0xDF, 0xA3}),
				Format: domain.AudioFormatWebM,
			})
			var pErr *domain.ProviderError
			if !errors.As(err, &pErr) {
				t.Fatalf("expected ProviderError, got %T: %v", err, err)
			}
			var appErr *appErrors.AppError
			if !errors.As(pErr.AppErr, &appErr) {
				t.Fatalf("expected AppError, got %T: %v", pErr.AppErr, pErr.AppErr)
			}
			if appErr.HTTPStatus != tc.wantStatus || appErr.Code != tc.wantCode {
				t.Fatalf("got (%d, %q), want (%d, %q)", appErr.HTTPStatus, appErr.Code, tc.wantStatus, tc.wantCode)
			}
			if strings.Contains(appErr.Message, "secret") {
				t.Fatalf("provider error leaked raw body: %q", appErr.Message)
			}
			if tc.wantRetry > 0 && pErr.RetryAfter != tc.wantRetry {
				t.Fatalf("got RetryAfter=%v, want %v", pErr.RetryAfter, tc.wantRetry)
			}
		})
	}
}
