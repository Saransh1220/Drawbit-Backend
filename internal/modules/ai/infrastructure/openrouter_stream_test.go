package infrastructure

import (
	"errors"
	"github.com/drawbit/backend/internal/modules/ai/domain"
	appErrors "github.com/drawbit/backend/pkg/errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestOpenRouterStreamEmitsBeforeCompletion(t *testing.T) {
	body, writer := io.Pipe()
	t.Cleanup(func() { _ = body.Close(); _ = writer.Close() })
	updates := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		_, err := readOpenRouterStream(body, func(delta string) error {
			updates <- delta
			return nil
		})
		done <- err
	}()
	if _, err := io.WriteString(writer, ": heartbeat\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-updates:
		if got != "hello" {
			t.Fatalf("delta = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("update was buffered until completion")
	}
	if _, err := io.WriteString(writer, "data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestOpenRouterStreamRejectsIncompleteOrFailedOutput(t *testing.T) {
	for _, suffix := range []string{"", "data: {\"error\":{\"message\":\"private\"}}\n\n", "data: [DONE]\n\n"} {
		body := strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n" + suffix)
		if _, err := readOpenRouterStream(body, func(string) error { return nil }); err == nil {
			t.Fatalf("accepted incomplete output with suffix %q", suffix)
		}
	}
}

func TestOpenRouterStreamClassifiesModelStop(t *testing.T) {
	cases := map[string]string{
		"length":         "length",
		"content_filter": "filtered",
		"error":          "unexpected_finish",
	}
	for finish, want := range cases {
		body := strings.NewReader(`data: {"choices":[{"finish_reason":"` + finish + `"}]}` + "\n\n")
		_, err := readOpenRouterStream(body, func(string) error { return nil })
		var providerErr *domain.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason != want {
			t.Fatalf("%s: expected safe reason %s, got %v", finish, want, err)
		}
	}
}

func TestReadChatStream_AssemblesFragmentedAndParallelToolCalls(t *testing.T) {
	body, writer := io.Pipe()
	t.Cleanup(func() { _ = body.Close(); _ = writer.Close() })
	var started []string
	done := make(chan domain.ProviderResponse, 1)
	errCh := make(chan error, 1)
	go func() {
		resp, err := readChatStream(body, func(ev domain.ProviderStreamEvent) error {
			if ev.Kind == "tool_start" {
				started = append(started, ev.ToolName)
			}
			return nil
		})
		done <- resp
		errCh <- err
	}()

	chunks := []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"recolor_shapes","arguments":""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"answer\":\"Blue\",\"styles\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"create_note","arguments":"{\"title\":\"T\""}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"[]}"}},{"index":1,"function":{"arguments":",\"markdown\":\"Hi\"}"}}]}}]}`,
		`data: {"choices":[{"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}
	for _, chunk := range chunks {
		if _, err := io.WriteString(writer, chunk+"\n\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-errCh; err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}
	resp := <-done
	if resp.FinishReason != "tool_calls" || len(resp.ToolCalls) != 2 {
		t.Fatalf("unexpected tool response: %+v", resp)
	}
	if resp.ToolCalls[0].ID != "call_1" || resp.ToolCalls[0].Name != "recolor_shapes" || resp.ToolCalls[0].Arguments != `{"answer":"Blue","styles":[]}` {
		t.Fatalf("bad call 0: %+v", resp.ToolCalls[0])
	}
	if resp.ToolCalls[1].ID != "call_2" || resp.ToolCalls[1].Name != "create_note" || resp.ToolCalls[1].Arguments != `{"title":"T","markdown":"Hi"}` {
		t.Fatalf("bad call 1: %+v", resp.ToolCalls[1])
	}
	if strings.Join(started, ",") != "recolor_shapes,create_note" {
		t.Fatalf("started = %v", started)
	}
}

func TestReadChatStream_RejectsEmptyStopAndExcessTools(t *testing.T) {
	empty := strings.NewReader("data: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	if _, err := readChatStream(empty, func(domain.ProviderStreamEvent) error { return nil }); err == nil {
		t.Fatal("expected empty stop stream to fail")
	}
	excess := strings.NewReader(`data: {"choices":[{"delta":{"tool_calls":[{"index":9,"id":"c","function":{"name":"x","arguments":"{}"}}]}}]}` + "\n\n")
	if _, err := readChatStream(excess, func(domain.ProviderStreamEvent) error { return nil }); err == nil {
		t.Fatal("expected out-of-range tool index to fail")
	}
}

func TestReadChatStream_ClassifiesErrorFrame(t *testing.T) {
	cases := []struct {
		name       string
		frame      string
		wantStatus int
		wantReason string
		wantCode   string
	}{
		{
			name:       "groq tool_use_failed",
			frame:      `data: {"error":{"message":"Tool call validation failed: private detail","type":"invalid_request_error","code":"tool_use_failed","status_code":400}}` + "\n\n",
			wantStatus: 400,
			wantReason: "http_400_tool_use_failed",
			wantCode:   domain.CodeProviderError,
		},
		{
			name:       "numeric 429 quota",
			frame:      `data: {"error":{"message":"rate limit","code":429}}` + "\n\n",
			wantStatus: 429,
			wantReason: "http_429",
			wantCode:   domain.CodeProviderQuota,
		},
		{
			name:       "service unavailable 503",
			frame:      `data: {"error":{"code":"service_unavailable","status_code":503}}` + "\n\n",
			wantStatus: 503,
			wantReason: "http_503_service_unavailable",
			wantCode:   domain.CodeProviderError,
		},
		{
			name:       "message only frame",
			frame:      `data: {"error":{"message":"private"}}` + "\n\n",
			wantStatus: 0,
			wantReason: "upstream_error_frame",
			wantCode:   domain.CodeProviderError,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readChatStream(strings.NewReader(tc.frame), func(domain.ProviderStreamEvent) error { return nil })
			var provErr *domain.ProviderError
			if !errors.As(err, &provErr) {
				t.Fatalf("expected *domain.ProviderError, got %T (%v)", err, err)
			}
			var appErr *appErrors.AppError
			if !errors.As(provErr.AppErr, &appErr) {
				t.Fatalf("expected *appErrors.AppError inside ProviderError, got %T (%v)", provErr.AppErr, provErr.AppErr)
			}
			if provErr.StatusCode != tc.wantStatus || provErr.Reason != tc.wantReason || appErr.Code != tc.wantCode {
				t.Fatalf("got status=%d reason=%q code=%q; want status=%d reason=%q code=%q",
					provErr.StatusCode, provErr.Reason, appErr.Code,
					tc.wantStatus, tc.wantReason, tc.wantCode)
			}
			if strings.Contains(appErr.Message, "private") {
				t.Fatalf("error message leaked upstream text: %q", appErr.Message)
			}
		})
	}
}
