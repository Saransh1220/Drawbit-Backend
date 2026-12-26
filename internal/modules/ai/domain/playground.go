package domain

import (
	"strings"
	"unicode/utf8"
)

const (
	NibIntentPlayground = "playground"

	PlaygroundBlueprintVersion = 1
	PlaygroundTemplateCheckout = "checkout_v1"

	ToolProposeCheckoutPlayground = "propose_checkout_playground"

	DefaultCheckoutQueueCapacity     = 5
	DefaultCheckoutProcessingDelayMs = 600
	DefaultCheckoutRetryDelayMs      = 2000
	DefaultCheckoutMaxAttempts       = 3

	MinCheckoutQueueCapacity     = 1
	MaxCheckoutQueueCapacity     = 20
	MinCheckoutProcessingDelayMs = 100
	MaxCheckoutProcessingDelayMs = 10000
	MinCheckoutRetryDelayMs      = 250
	MaxCheckoutRetryDelayMs      = 30000
	MinCheckoutMaxAttempts       = 1
	MaxCheckoutMaxAttempts       = 8
	MaxPlaygroundTitleRunes      = 80
)

// PlaygroundTemplateConfig holds bounded scalar options for the checkout template.
type PlaygroundTemplateConfig struct {
	QueueCapacity     int `json:"queueCapacity"`
	ProcessingDelayMs int `json:"processingDelayMs"`
	RetryDelayMs      int `json:"retryDelayMs"`
	MaxAttempts       int `json:"maxAttempts"`
}

// PlaygroundBlueprint is the versioned, validated contract shared between Nib and Drawbit's local engine.
type PlaygroundBlueprint struct {
	Version      int                      `json:"version"`
	TemplateKind string                   `json:"templateKind"`
	Title        string                   `json:"title"`
	Config       PlaygroundTemplateConfig `json:"config"`
}

// ProposeCheckoutPlaygroundArgs is the strict wire schema for the allowlisted Playground tool call.
type ProposeCheckoutPlaygroundArgs struct {
	Title             string `json:"title"`
	Answer            string `json:"answer"`
	QueueCapacity     int    `json:"queueCapacity"`
	ProcessingDelayMs int    `json:"processingDelayMs"`
	RetryDelayMs      int    `json:"retryDelayMs"`
	MaxAttempts       int    `json:"maxAttempts"`
}

// DefaultCheckoutConfig returns the documented Milestone 1 teaching defaults.
func DefaultCheckoutConfig() PlaygroundTemplateConfig {
	return PlaygroundTemplateConfig{
		QueueCapacity:     DefaultCheckoutQueueCapacity,
		ProcessingDelayMs: DefaultCheckoutProcessingDelayMs,
		RetryDelayMs:      DefaultCheckoutRetryDelayMs,
		MaxAttempts:       DefaultCheckoutMaxAttempts,
	}
}

// ValidatePlaygroundBlueprint enforces version, allowlisted template kind, safe title, and bounded integers.
func ValidatePlaygroundBlueprint(raw PlaygroundBlueprint) (PlaygroundBlueprint, error) {
	if raw.Version != PlaygroundBlueprintVersion {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground blueprint version is not supported.")
	}
	if raw.TemplateKind != PlaygroundTemplateCheckout {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground template kind is not supported.")
	}
	title := strings.TrimSpace(raw.Title)
	if title == "" ||
		utf8.RuneCountInString(title) > MaxPlaygroundTitleRunes ||
		strings.ContainsAny(title, "<>\r\n\t") ||
		hasUnsafeText(title) ||
		externalURLPattern.MatchString(title) {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground title is invalid or unsafe.")
	}
	cfg := raw.Config
	if cfg.QueueCapacity < MinCheckoutQueueCapacity || cfg.QueueCapacity > MaxCheckoutQueueCapacity {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground queue capacity is out of range.")
	}
	if cfg.ProcessingDelayMs < MinCheckoutProcessingDelayMs || cfg.ProcessingDelayMs > MaxCheckoutProcessingDelayMs {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground processing delay is out of range.")
	}
	if cfg.RetryDelayMs < MinCheckoutRetryDelayMs || cfg.RetryDelayMs > MaxCheckoutRetryDelayMs {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground retry delay is out of range.")
	}
	if cfg.MaxAttempts < MinCheckoutMaxAttempts || cfg.MaxAttempts > MaxCheckoutMaxAttempts {
		return PlaygroundBlueprint{}, ErrProviderInvalidOutput("Playground max attempts is out of range.")
	}
	return PlaygroundBlueprint{
		Version:      PlaygroundBlueprintVersion,
		TemplateKind: PlaygroundTemplateCheckout,
		Title:        title,
		Config:       cfg,
	}, nil
}
