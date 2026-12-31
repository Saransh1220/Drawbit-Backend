package config

import (
	"fmt"
	"strings"
	"time"
)

// AIWorkflowConfig overrides server defaults for one model-backed workflow.
type AIWorkflowConfig struct {
	Provider  string
	Model     string
	MaxTokens int
	Timeout   time.Duration
}

// ChatModel returns the global model for the selected chat provider.
func (c AIConfig) ChatModel(provider string) string {
	if provider == AIProviderGroq {
		if c.GroqModel == "" {
			return DefaultGroqAIModel
		}
		return c.GroqModel
	}
	return c.OpenRouterModel
}

func (c AIConfig) ResolveWorkflow(workflow AIWorkflowConfig) AIWorkflowConfig {
	if workflow.Provider == "" {
		workflow.Provider = c.EffectiveProvider()
	}
	if workflow.Model == "" {
		workflow.Model = c.ChatModel(workflow.Provider)
	}
	return workflow
}

func loadAIWorkflow(prefix string) AIWorkflowConfig {
	return AIWorkflowConfig{
		Provider:  strings.ToLower(strings.TrimSpace(getEnv(prefix+"_PROVIDER", ""))),
		Model:     strings.TrimSpace(getEnv(prefix+"_MODEL", "")),
		MaxTokens: getEnvAsInt(prefix+"_MAX_TOKENS", 0),
		Timeout:   getEnvAsDuration(prefix+"_TIMEOUT", 0),
	}
}

func (c AIConfig) validateWorkflow(name string, workflow AIWorkflowConfig) error {
	if workflow.MaxTokens < 0 || workflow.Timeout < 0 {
		return fmt.Errorf("%s token and timeout overrides must be non-negative", name)
	}
	resolved := c.ResolveWorkflow(workflow)
	switch resolved.Provider {
	case AIProviderOpenRouter:
		if strings.TrimSpace(c.OpenRouterAPIKey) == "" {
			return fmt.Errorf("OPENROUTER_API_KEY is required for %s", name)
		}
	case AIProviderGroq:
		if strings.TrimSpace(c.GroqAPIKey) == "" {
			return fmt.Errorf("GROQ_API_KEY is required for %s", name)
		}
	default:
		return fmt.Errorf("%s_PROVIDER must be openrouter or groq", name)
	}
	if strings.TrimSpace(resolved.Model) == "" {
		return fmt.Errorf("%s requires a configured model", name)
	}
	return nil
}
