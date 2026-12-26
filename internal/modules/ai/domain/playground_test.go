package domain

import (
	"encoding/json"
	"os"
	"testing"
)

type playgroundFixtureFile struct {
	Version int `json:"version"`
	Valid   []struct {
		Name      string              `json:"name"`
		Blueprint PlaygroundBlueprint `json:"blueprint"`
	} `json:"valid"`
	Invalid []struct {
		Name      string              `json:"name"`
		Blueprint PlaygroundBlueprint `json:"blueprint"`
	} `json:"invalid"`
}

func TestValidatePlaygroundBlueprintSharedFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/checkout_blueprints.json")
	if err != nil {
		t.Fatalf("read shared fixtures: %v", err)
	}
	var fixtures playgroundFixtureFile
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatalf("unmarshal shared fixtures: %v", err)
	}
	if fixtures.Version != PlaygroundBlueprintVersion {
		t.Fatalf("unexpected fixture version %d", fixtures.Version)
	}
	for _, tc := range fixtures.Valid {
		t.Run("valid/"+tc.Name, func(t *testing.T) {
			got, err := ValidatePlaygroundBlueprint(tc.Blueprint)
			if err != nil {
				t.Fatalf("expected valid blueprint, got %v", err)
			}
			if got.TemplateKind != PlaygroundTemplateCheckout || got.Version != PlaygroundBlueprintVersion {
				t.Fatalf("unexpected normalized blueprint: %+v", got)
			}
		})
	}
	for _, tc := range fixtures.Invalid {
		t.Run("invalid/"+tc.Name, func(t *testing.T) {
			if _, err := ValidatePlaygroundBlueprint(tc.Blueprint); err == nil {
				t.Fatalf("expected invalid blueprint %q to fail validation", tc.Name)
			}
		})
	}
}

func TestPlaygroundToolTurnAndIntentValidation(t *testing.T) {
	req, err := ValidateRequest(GenerateRequest{
		RequestID:  "550e8400-e29b-41d4-a716-446655440000",
		Mode:       ModeNib,
		Prompt:     "Build me a tiny checkout system I can play with.",
		Theme:      ThemeDark,
		NibVersion: NibProtocolVersion,
		NibScope:   NibScopeCanvas,
		NibIntent:  NibIntentPlayground,
	})
	if err != nil {
		t.Fatalf("expected playground intent request to be valid, got %v", err)
	}

	// Fingerprints must separate playground intent from explain/edit intents.
	editReq := req
	editReq.NibIntent = NibIntentEdit
	if req.Fingerprint() == editReq.Fingerprint() {
		t.Fatalf("expected distinct fingerprints for playground vs edit intent")
	}

	// Valid propose_checkout_playground tool call.
	res, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-1",
			Name:      ToolProposeCheckoutPlayground,
			Arguments: `{"title":"Checkout sandbox","answer":"Ready to play with a client, queue, and payment worker.","queueCapacity":5,"processingDelayMs":600,"retryDelayMs":2000,"maxAttempts":3}`,
		},
	})
	if err != nil {
		t.Fatalf("expected valid playground tool call, got %v", err)
	}
	if res.Playground == nil || res.Playground.Config != DefaultCheckoutConfig() {
		t.Fatalf("unexpected playground result: %+v", res.Playground)
	}

	// Reject unknown fields (e.g. arbitrary code or external URL).
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-2",
			Name:      ToolProposeCheckoutPlayground,
			Arguments: `{"title":"Bad","answer":"x","queueCapacity":5,"processingDelayMs":600,"retryDelayMs":2000,"maxAttempts":3,"code":"alert(1)"}`,
		},
	}); err == nil {
		t.Fatalf("expected unknown field in playground tool call to be rejected")
	}

	// Reject combining playground blueprint with create_diagram or ask_clarification.
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-3",
			Name:      ToolProposeCheckoutPlayground,
			Arguments: `{"title":"Checkout sandbox","answer":"ok","queueCapacity":5,"processingDelayMs":600,"retryDelayMs":2000,"maxAttempts":3}`,
		},
		{
			ID:        "tc-4",
			Name:      ToolAskClarification,
			Arguments: `{"question":"Which mode?","options":["A"]}`,
		},
	}); err == nil {
		t.Fatalf("expected combining playground with clarification to fail")
	}

	// Reject unsupported tool in playground intent.
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-5",
			Name:      ToolCreateDiagram,
			Arguments: `{"title":"Flow","subtitle":"","answer":"ok","nodes":[{"id":"p1","label":"A","nodeKind":"step","tone":"neutral","lane":"main","componentId":""}],"edges":[]}`,
		},
	}); err == nil {
		t.Fatalf("expected create_diagram to be rejected in playground intent")
	}

	// Reject out-of-range config.
	if _, err := CompleteNibToolTurn(req, "", []ToolCall{
		{
			ID:        "tc-6",
			Name:      ToolProposeCheckoutPlayground,
			Arguments: `{"title":"Checkout sandbox","answer":"ok","queueCapacity":999,"processingDelayMs":600,"retryDelayMs":2000,"maxAttempts":3}`,
		},
	}); err == nil {
		t.Fatalf("expected out-of-range queueCapacity to fail")
	}
}
