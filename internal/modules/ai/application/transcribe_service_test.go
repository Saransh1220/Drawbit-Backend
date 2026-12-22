package application

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
	appErrors "github.com/drawbit/backend/pkg/errors"
)

type fakeTranscriber struct {
	called bool
	resp   domain.TranscribeResponse
	err    error
}

func (f *fakeTranscriber) Transcribe(context.Context, domain.TranscribeRequest) (domain.TranscribeResponse, error) {
	f.called = true
	return f.resp, f.err
}

type fakeEntitlement struct {
	plus bool
	err  error
}

func (f fakeEntitlement) HasActivePlus(context.Context, string) (bool, error) {
	return f.plus, f.err
}

type fakeSTTLimiter struct {
	called   bool
	released bool
	retry    time.Duration
	err      error
}

func (f *fakeSTTLimiter) Acquire(context.Context, string) (func(), time.Duration, error) {
	f.called = true
	return func() { f.released = true }, f.retry, f.err
}

func validSTTConfig() config.STTConfig {
	return config.STTConfig{
		Enabled:             true,
		GroqAPIKey:          "gsk_test",
		Model:               "whisper-large-v3-turbo",
		PerAccountPerMinute: 10,
		PerAccountPerDay:    100,
		GlobalPerMinute:     18,
		GlobalPerDay:        1800,
		GlobalConcurrency:   4,
		RequestDeadline:     5 * time.Second,
		ProviderTimeout:     3 * time.Second,
		MaxAudioBytes:       5 << 20,
	}
}

func validAudioReq() domain.TranscribeRequest {
	data := make([]byte, domain.MinAudioBytes+16)
	copy(data, []byte{0x1A, 0x45, 0xDF, 0xA3})
	return domain.TranscribeRequest{Audio: data, Format: domain.AudioFormatWebM, Language: "en"}
}

func TestTranscribeServiceDeniesNonPlusBeforeLimiterAndProvider(t *testing.T) {
	tr := &fakeTranscriber{}
	lim := &fakeSTTLimiter{}
	svc := NewTranscribeService(validSTTConfig(), tr, fakeEntitlement{plus: false}, lim)

	_, err := svc.Transcribe(context.Background(), "user-1", validAudioReq())
	var appErr *appErrors.AppError
	if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected 403, got %v", err)
	}
	if lim.called || tr.called {
		t.Fatalf("limiter or transcriber should not be called for non-Plus users")
	}
}

func TestTranscribeServiceSuccessReleasesLimiter(t *testing.T) {
	tr := &fakeTranscriber{resp: domain.TranscribeResponse{Text: "Draw Redis cache", Language: "en"}}
	lim := &fakeSTTLimiter{}
	svc := NewTranscribeService(validSTTConfig(), tr, fakeEntitlement{plus: true}, lim)

	out, err := svc.Transcribe(context.Background(), "user-1", validAudioReq())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Response.Text != "Draw Redis cache" {
		t.Fatalf("unexpected text: %q", out.Response.Text)
	}
	if !lim.released {
		t.Fatalf("expected limiter slot to be released")
	}
}

func TestTranscribeServiceDisabled(t *testing.T) {
	cfg := validSTTConfig()
	cfg.Enabled = false
	svc := NewTranscribeService(cfg, &fakeTranscriber{}, fakeEntitlement{plus: true}, &fakeSTTLimiter{})

	_, err := svc.Transcribe(context.Background(), "user-1", validAudioReq())
	var appErr *appErrors.AppError
	if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusServiceUnavailable || appErr.Code != domain.CodeSTTDisabled {
		t.Fatalf("expected 503 STT_DISABLED, got %v", err)
	}
}

func TestTranscribeServicePropagatesRateLimitRetryAfter(t *testing.T) {
	lim := &fakeSTTLimiter{err: domain.ErrRateLimited(domain.CodeRateLimited, "wait"), retry: 12 * time.Second}
	tr := &fakeTranscriber{}
	svc := NewTranscribeService(validSTTConfig(), tr, fakeEntitlement{plus: true}, lim)

	out, err := svc.Transcribe(context.Background(), "user-1", validAudioReq())
	var appErr *appErrors.AppError
	if !errors.As(err, &appErr) || appErr.HTTPStatus != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %v", err)
	}
	if out.RetryAfter != 12*time.Second || tr.called {
		t.Fatalf("expected RetryAfter=12s and no provider call, got retry=%v called=%v", out.RetryAfter, tr.called)
	}
}
