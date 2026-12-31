package infrastructure

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/drawbit/backend/internal/modules/ai/domain"
	"github.com/drawbit/backend/internal/shared/config"
)

func TestOpenRouterClientSuccessAndCompatibilityModes(t *testing.T) {
	var seenAuth string
	var seenBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenBody = nil
		if err := json.NewDecoder(r.Body).Decode(&seenBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{\"mermaid\":\"flowchart LR\\nA-->B\",\"markdown\":\"\",\"answer\":\"Done\"}"}}]}`))
	}))
	defer server.Close()

	client := NewOpenRouterClient(config.AIConfig{
		OpenRouterAPIKey:   "sk-test-secret",
		OpenRouterModel:    "openrouter/free",
		OpenRouterJSONMode: config.AIJSONModeSchema,
	}, WithEndpoint(server.URL))

	resp, err := client.Generate(t.Context(), domain.ProviderRequest{
		Mode:         domain.ModeDiagram,
		SystemPrompt: "sys",
		UserPrompt:   "usr",
		MaxTokens:    800,
		SchemaName:   "drawbit_diagram_v1",
		JSONSchema:   map[string]any{"type": "object"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if seenAuth != "Bearer sk-test-secret" {
		t.Fatalf("unexpected auth header: %q", seenAuth)
	}
	if seenBody["model"] != "openrouter/free" || seenBody["stream"] != false {
		t.Fatalf("unexpected payload: %+v", seenBody)
	}
	if seenBody["provider"] == nil {
		t.Fatal("expected provider.require_parameters in json_schema mode")
	}
	if seenBody["reasoning"] == nil {
		t.Fatal("expected reasoning disabled payload by default")
	}
	if !strings.Contains(resp.Content, "flowchart LR") {
		t.Fatalf("unexpected content: %q", resp.Content)
	}

	compat := NewOpenRouterClient(config.AIConfig{
		OpenRouterAPIKey:   "sk-test-secret",
		OpenRouterModel:    "openrouter/free",
		OpenRouterJSONMode: config.AIJSONModeObject,
		ReasoningEnabled:   true,
	}, WithEndpoint(server.URL))
	if _, err := compat.Generate(t.Context(), domain.ProviderRequest{
		Mode: domain.ModeDiagram, SystemPrompt: "s", UserPrompt: "u", MaxTokens: 500, SchemaName: "x", JSONSchema: map[string]any{},
	}); err != nil {
		t.Fatalf("json_object compatibility mode failed: %v", err)
	}
	if seenBody["provider"] != nil {
		t.Fatal("did not expect provider.require_parameters in json_object mode")
	}
	if seenBody["reasoning"] != nil {
		t.Fatal("did not expect reasoning override when ReasoningEnabled is true")
	}

	groq := NewOpenRouterClient(config.AIConfig{
		Provider:           config.AIProviderGroq,
		GroqAPIKey:         "gsk-test-secret",
		GroqModel:          config.DefaultGroqAIModel,
		OpenRouterJSONMode: config.AIJSONModeSchema,
		ReasoningEnabled:   true,
	}, WithEndpoint(server.URL))
	if _, err := groq.Generate(t.Context(), domain.ProviderRequest{
		Mode: domain.ModeNib, SystemPrompt: "s", UserPrompt: "u", MaxTokens: 4096, SchemaName: "drawbit_nib_unified_v1", JSONSchema: map[string]any{"type": "object"},
	}); err != nil {
		t.Fatalf("groq gpt-oss mode failed: %v", err)
	}
	if seenAuth != "Bearer gsk-test-secret" {
		t.Fatalf("unexpected groq auth header: %q", seenAuth)
	}
	if seenBody["model"] != config.DefaultGroqAIModel || seenBody["max_completion_tokens"] != float64(4096) {
		t.Fatalf("unexpected groq payload: %+v", seenBody)
	}
	if seenBody["max_tokens"] != nil || seenBody["provider"] != nil || seenBody["reasoning"] != nil {
		t.Fatalf("groq payload must omit OpenRouter-specific fields: %+v", seenBody)
	}
	if seenBody["reasoning_effort"] != "medium" || seenBody["include_reasoning"] != false {
		t.Fatalf("expected medium reasoning effort and excluded reasoning for gpt-oss: %+v", seenBody)
	}
	rf, _ := seenBody["response_format"].(map[string]any)
	js, _ := rf["json_schema"].(map[string]any)
	if js["strict"] != true {
		t.Fatalf("expected strict json_schema for gpt-oss, got %+v", rf)
	}

	groqOther := NewOpenRouterClient(config.AIConfig{
		Provider:           config.AIProviderGroq,
		GroqAPIKey:         "gsk-test-secret",
		GroqModel:          "meta-llama/llama-4-maverick-17b-128e-instruct",
		OpenRouterJSONMode: config.AIJSONModeSchema,
	}, WithEndpoint(server.URL))
	if _, err := groqOther.Generate(t.Context(), domain.ProviderRequest{
		Mode: domain.ModeNib, SystemPrompt: "s", UserPrompt: "u", MaxTokens: 4096, SchemaName: "drawbit_nib_unified_v1", JSONSchema: map[string]any{"type": "object"},
	}); err != nil {
		t.Fatalf("groq non-gpt-oss mode failed: %v", err)
	}
	if seenBody["reasoning_effort"] != nil || seenBody["include_reasoning"] != nil {
		t.Fatalf("non-gpt-oss groq model must omit reasoning params: %+v", seenBody)
	}
	rf, _ = seenBody["response_format"].(map[string]any)
	js, _ = rf["json_schema"].(map[string]any)
	if js["strict"] != false {
		t.Fatalf("expected non-strict json_schema for non-gpt-oss groq model, got %+v", rf)
	}
}

func TestOpenRouterClientToolCallingPayloadsByModel(t *testing.T) {
	var seenBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenBody = nil
		if err := json.NewDecoder(r.Body).Decode(&seenBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"ask_clarification\",\"arguments\":\"{\\\"question\\\":\\\"Which?\\\",\\\"options\\\":[]}\"}}]}}]}\n\ndata: {\"choices\":[{\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()

	req := domain.ProviderRequest{
		Mode:       domain.ModeNib,
		MaxTokens:  4096,
		ToolChoice: "auto",
		Tools:      []domain.ToolDef{{Name: "ask_clarification", Description: "Ask", Parameters: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"question", "options"}, "properties": map[string]any{"question": map[string]any{"type": "string"}, "options": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}}},
	}

	gpt := NewOpenRouterClient(config.AIConfig{Provider: config.AIProviderGroq, GroqAPIKey: "gsk", GroqModel: config.DefaultGroqAIModel}, WithEndpoint(server.URL))
	if resp, err := gpt.StreamTools(t.Context(), req, func(domain.ProviderStreamEvent) error { return nil }); err != nil || len(resp.ToolCalls) != 1 {
		t.Fatalf("gpt-oss tool stream failed: %v %+v", err, resp)
	}
	if seenBody["parallel_tool_calls"] != false || seenBody["response_format"] != nil || seenBody["tool_choice"] != "auto" {
		t.Fatalf("unexpected gpt-oss tool payload: %+v", seenBody)
	}
	gptTools := seenBody["tools"].([]any)
	gptFn := gptTools[0].(map[string]any)["function"].(map[string]any)
	if gptFn["strict"] == true {
		t.Fatalf("expected non-strict tool def on groq gpt-oss, got %+v", gptFn)
	}

	qwen := NewOpenRouterClient(config.AIConfig{Provider: config.AIProviderGroq, GroqAPIKey: "gsk", GroqModel: "qwen/qwen3.8-27b"}, WithEndpoint(server.URL))
	if _, err := qwen.StreamTools(t.Context(), req, func(domain.ProviderStreamEvent) error { return nil }); err != nil {
		t.Fatalf("qwen tool stream failed: %v", err)
	}
	if seenBody["parallel_tool_calls"] != true || seenBody["reasoning_format"] != "parsed" {
		t.Fatalf("unexpected qwen tool payload: %+v", seenBody)
	}
	tools := seenBody["tools"].([]any)
	fn := tools[0].(map[string]any)["function"].(map[string]any)
	if fn["strict"] == true {
		t.Fatalf("expected non-strict tool def on qwen, got %+v", fn)
	}

	or := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "or", OpenRouterModel: "openrouter/free"}, WithEndpoint(server.URL))
	if _, err := or.StreamTools(t.Context(), req, func(domain.ProviderStreamEvent) error { return nil }); err != nil {
		t.Fatalf("openrouter tool stream failed: %v", err)
	}
	if seenBody["parallel_tool_calls"] != nil || seenBody["provider"] == nil || seenBody["response_format"] != nil {
		t.Fatalf("unexpected openrouter tool payload: %+v", seenBody)
	}
}

func TestOpenRouterClientErrorMappingAndBounds(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		headers   map[string]string
		body      string
		wantCode  string
		wantRetry time.Duration
	}{
		{
			name:      "429 bounded retry-after",
			status:    http.StatusTooManyRequests,
			headers:   map[string]string{"Retry-After": "99999"},
			body:      `{"error":{"message":"secret upstream detail"}}`,
			wantCode:  domain.CodeProviderQuota,
			wantRetry: time.Duration(domain.MaxRetryAfterSeconds) * time.Second,
		},
		{
			name:     "500 sanitized",
			status:   http.StatusInternalServerError,
			body:     `sensitive internal provider stack trace`,
			wantCode: domain.CodeProviderError,
		},
		{
			name:     "200 embedded error",
			status:   http.StatusOK,
			body:     `{"error":{"code":502,"message":"upstream failed"}}`,
			wantCode: domain.CodeProviderError,
		},
		{
			name:     "empty choices",
			status:   http.StatusOK,
			body:     `{"choices":[]}`,
			wantCode: domain.CodeProviderInvalid,
		},
		{
			name:     "refusal",
			status:   http.StatusOK,
			body:     `{"choices":[{"finish_reason":"stop","message":{"refusal":"Cannot do that"}}]}`,
			wantCode: domain.CodeProviderInvalid,
		},
		{
			name:     "truncated output",
			status:   http.StatusOK,
			body:     `{"choices":[{"finish_reason":"length","message":{"content":"{\"mermaid\":\"flow"}}]}`,
			wantCode: domain.CodeProviderInvalid,
		},
		{
			name:     "oversized body",
			status:   http.StatusOK,
			body:     `{"choices":[{"message":{"content":"` + strings.Repeat("x", domain.MaxProviderBodyBytes+10) + `"}}]}`,
			wantCode: domain.CodeProviderInvalid,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "k", OpenRouterModel: "m"}, WithEndpoint(srv.URL))
			_, err := c.Generate(t.Context(), domain.ProviderRequest{Mode: domain.ModeDiagram, MaxTokens: 100})
			var pErr *domain.ProviderError
			if !errors.As(err, &pErr) {
				t.Fatalf("expected ProviderError, got %T (%v)", err, err)
			}
			if !strings.Contains(pErr.Error(), tc.wantCode) {
				t.Fatalf("got error %q, want code %s", pErr.Error(), tc.wantCode)
			}
			if strings.Contains(pErr.Error(), "sensitive") || strings.Contains(pErr.Error(), "secret upstream") {
				t.Fatalf("raw provider body leaked into error: %s", pErr.Error())
			}
			if tc.wantRetry > 0 && pErr.RetryAfter != tc.wantRetry {
				t.Fatalf("got retryAfter %v, want %v", pErr.RetryAfter, tc.wantRetry)
			}
		})
	}
}

func TestOpenRouterClientBlocksRedirectsAndHonorsCancel(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("client must not follow redirects")
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	c := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "k", OpenRouterModel: "m"}, WithEndpoint(redirector.URL))
	if _, err := c.Generate(t.Context(), domain.ProviderRequest{Mode: domain.ModeDiagram, MaxTokens: 100}); err == nil {
		t.Fatal("expected redirect to fail")
	}

	ctx, cancel := context.WithCancel(t.Context())
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer slow.Close()
	cSlow := NewOpenRouterClient(config.AIConfig{OpenRouterAPIKey: "k", OpenRouterModel: "m"}, WithEndpoint(slow.URL))
	if _, err := cSlow.Generate(ctx, domain.ProviderRequest{Mode: domain.ModeDiagram, MaxTokens: 100}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestOpenRouterClientMultiRoundToolMessagesAndForcedChoice(t *testing.T) {
	var seenBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenBody = nil
		if err := json.NewDecoder(r.Body).Decode(&seenBody); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_final\",\"function\":{\"name\":\"submit_interviewer_turn\",\"arguments\":\"{\\\"intent\\\":\\\"follow_up\\\",\\\"reply\\\":\\\"Why?\\\"}\"}}]}}]}\n\ndata: {\"choices\":[{\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()

	client := NewOpenRouterClient(config.AIConfig{
		OpenRouterAPIKey: "sk-test",
		OpenRouterModel:  "openai/gpt-4o-mini",
	}, WithEndpoint(server.URL))

	resp, err := client.StreamTools(t.Context(), domain.ProviderRequest{
		Mode:      domain.ModeInterview,
		MaxTokens: 1024,
		Messages: []domain.ProviderMessage{
			{Role: "system", Content: "Interviewer system"},
			{Role: "user", Content: "Candidate turn"},
			{Role: "assistant", ToolCalls: []domain.ToolCall{{ID: "call_read_1", Name: "lookup_interview_fact", Arguments: `{"topics":["volume"]}`}}},
			{Role: "tool", ToolCallID: "call_read_1", Content: `{"facts":[]}`},
		},
		Tools: []domain.ToolDef{{
			Name:        "submit_interviewer_turn",
			Description: "Submit turn",
			Parameters:  map[string]any{"type": "object"},
		}},
		ForcedToolName: "submit_interviewer_turn",
	}, func(domain.ProviderStreamEvent) error { return nil })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "submit_interviewer_turn" {
		t.Fatalf("unexpected tool calls: %+v", resp.ToolCalls)
	}
	msgs, ok := seenBody["messages"].([]any)
	if !ok || len(msgs) != 4 {
		t.Fatalf("expected 4 round-trip messages, got %+v", seenBody["messages"])
	}
	assistantMsg := msgs[2].(map[string]any)
	if assistantMsg["role"] != "assistant" || assistantMsg["content"] != nil {
		t.Fatalf("expected assistant tool-call message with null content, got %+v", assistantMsg)
	}
	toolCalls := assistantMsg["tool_calls"].([]any)
	tc0 := toolCalls[0].(map[string]any)
	if tc0["id"] != "call_read_1" || tc0["type"] != "function" {
		t.Fatalf("unexpected tool_call wire shape: %+v", tc0)
	}
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_read_1" {
		t.Fatalf("unexpected tool result message: %+v", toolMsg)
	}
	choice, ok := seenBody["tool_choice"].(map[string]any)
	if !ok || choice["type"] != "function" {
		t.Fatalf("expected forced function tool_choice, got %+v", seenBody["tool_choice"])
	}
	fn := choice["function"].(map[string]any)
	if fn["name"] != "submit_interviewer_turn" {
		t.Fatalf("unexpected forced tool name: %+v", fn)
	}
	if seenBody["reasoning"] != nil {
		t.Fatalf("expected non-reasoning OpenAI model to omit reasoning param, got %+v", seenBody["reasoning"])
	}
}

func TestChatRequestChoosesWorkflowEndpointAndModel(t *testing.T) {
	type observation struct {
		path    string
		auth    string
		payload openRouterPayload
	}
	observed := make(chan observation, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := observation{path: r.URL.Path, auth: r.Header.Get("Authorization")}
		if err := json.NewDecoder(r.Body).Decode(&req.payload); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		observed <- req
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: {\"choices\":[{\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()

	client := NewOpenRouterClient(config.AIConfig{
		OpenRouterBaseURL: server.URL + "/openrouter", OpenRouterAPIKey: "router-test", OpenRouterModel: "default-model",
		GroqBaseURL: server.URL + "/groq", GroqAPIKey: "groq-test",
	})
	for _, tc := range []struct {
		req               domain.ProviderRequest
		path, auth, model string
	}{
		{domain.ProviderRequest{MaxTokens: 128}, "/openrouter", "Bearer router-test", "default-model"},
		{domain.ProviderRequest{Provider: config.AIProviderGroq, Model: "workflow-model", MaxTokens: 128}, "/groq", "Bearer groq-test", "workflow-model"},
	} {
		if _, err := client.StreamTools(t.Context(), tc.req, func(domain.ProviderStreamEvent) error { return nil }); err != nil {
			t.Fatal(err)
		}
		got := <-observed
		if got.path != tc.path || got.auth != tc.auth || got.payload.Model != tc.model {
			t.Fatalf("unexpected routing: path=%s model=%s", got.path, got.payload.Model)
		}
	}
}
