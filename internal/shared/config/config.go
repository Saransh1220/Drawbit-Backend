package config

import (
	"encoding/base64"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/drawbit/backend/internal/shared/crypto"
	"github.com/joho/godotenv"
)

// Config represents the application's central configuration structure.
type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Redis    RedisConfig
	Auth     AuthConfig
	Storage  StorageConfig
	Crypto   CryptoConfig
	Billing  BillingConfig
	AI       AIConfig
	STT      STTConfig
	CORS     CORSConfig
}

type ServerConfig struct {
	Port   string
	Host   string
	Env    string // "development", "staging", "production"
	AppURL string // Frontend origin URL for CORS and redirects
}

type DatabaseConfig struct {
	URL             string
	MaxConns        int32
	MinConns        int32
	MaxConnIdleTime time.Duration
}

type RedisConfig struct {
	URL string
}

type AuthConfig struct {
	JWTSecret           string
	JWTIssuer           string
	AccessTokenTTL      time.Duration
	RefreshTokenTTL     time.Duration
	GoogleClientID      string
	BootstrapAdminEmail string
}

// StorageConfig holds credentials for Cloudflare R2 (S3-compatible API).
type StorageConfig struct {
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	PublicURL       string
}

// CryptoConfig holds the 32-byte secret key for AES-256-GCM encryption at rest.
type CryptoConfig struct {
	StudioPruningEnabled bool
	CanvasEnabled        bool
	AtRestKeyBase64      string
	AtRestKeyID          string
	AtRestDecryptKeys    string
}

func (c CryptoConfig) OptionalKeyring() (*crypto.Keyring, error) {
	if strings.TrimSpace(c.AtRestKeyID) == "" && strings.TrimSpace(c.AtRestKeyBase64) == "" {
		return nil, nil
	}
	return crypto.NewKeyring(c.AtRestKeyID, c.AtRestKeyBase64, c.AtRestDecryptKeys)
}

func (c CryptoConfig) CanvasKeyring() (*crypto.Keyring, error) {
	if !c.CanvasEnabled {
		return nil, nil
	}
	return crypto.NewKeyring(c.AtRestKeyID, c.AtRestKeyBase64, c.AtRestDecryptKeys)
}

// BillingConfig holds configuration for Dodo Payments.
type BillingConfig struct {
	APIKey         string
	WebhookKey     []byte
	MonthlyCredits int
	PlusProductID  string
	Environment    string // "test_mode" or "live_mode"
}

const (
	BillingTestMode = "test_mode"
	BillingLiveMode = "live_mode"
)

func (c BillingConfig) Enabled() bool {
	return c.APIKey != ""
}

func (c BillingConfig) validate(appURL string) error {
	if len(c.WebhookKey) != 0 && !c.Enabled() {
		return fmt.Errorf("DODO_PAYMENTS_WEBHOOK_KEY requires Dodo billing configuration")
	}
	if c.Environment != BillingTestMode && c.Environment != BillingLiveMode {
		return fmt.Errorf("DODO_PAYMENTS_ENVIRONMENT must be test_mode or live_mode")
	}
	if (c.APIKey == "") != (c.PlusProductID == "") {
		return fmt.Errorf("DODO_PAYMENTS_API_KEY and DODO_PLUS_PRODUCT_ID must be set together")
	}
	if !c.Enabled() {
		return nil
	}
	if (strings.HasPrefix(c.APIKey, "dodo_test_") && c.Environment != BillingTestMode) ||
		(strings.HasPrefix(c.APIKey, "dodo_live_") && c.Environment != BillingLiveMode) {
		return fmt.Errorf("DODO_PAYMENTS_API_KEY does not match DODO_PAYMENTS_ENVIRONMENT")
	}

	origin, err := url.Parse(appURL)
	if err != nil || origin.Hostname() == "" || origin.User != nil ||
		(origin.Scheme != "http" && origin.Scheme != "https") ||
		(origin.Path != "" && origin.Path != "/") || origin.RawQuery != "" ||
		origin.ForceQuery || strings.Contains(appURL, "#") {
		return fmt.Errorf("DODO_APP_BASE_URL or APP_URL must be an HTTP(S) frontend origin")
	}
	if c.Environment == BillingLiveMode && origin.Scheme != "https" {
		return fmt.Errorf("DODO_APP_BASE_URL or APP_URL must use HTTPS in live_mode")
	}
	return nil
}

const (
	DefaultOpenRouterEndpoint = "https://openrouter.ai/api/v1/chat/completions"
	DefaultGroqChatEndpoint   = "https://api.groq.com/openai/v1/chat/completions"
	DefaultGroqAIModel        = "openai/gpt-oss-120b"
	AIProviderOpenRouter      = "openrouter"
	AIProviderGroq            = "groq"
	AIJSONModeSchema          = "json_schema"
	AIJSONModeObject          = "json_object"
)

// AIConfig holds settings for server-side AI generation (OpenRouter or Groq).
type AIConfig struct {
	Enabled                 bool
	NibEnabled              bool
	PlaygroundEnabled       bool
	InterviewEnabled        bool
	Canvas                  AIWorkflowConfig
	Playground              AIWorkflowConfig
	Interview               AIWorkflowConfig
	Debrief                 AIWorkflowConfig
	Provider                string
	OpenRouterAPIKey        string
	OpenRouterModel         string
	OpenRouterJSONMode      string
	OpenRouterBaseURL       string
	GroqAPIKey              string
	GroqModel               string
	GroqBaseURL             string
	ReasoningEnabled        bool
	PerAccountPerMinute     int
	PerAccountPerHour       int
	GlobalPerMinute         int
	GlobalConcurrency       int
	MaxOutputTokensDiagram  int
	MaxOutputTokensSketch   int
	MaxOutputTokensNodeDocs int
	RequestDeadline         time.Duration
	ProviderTimeout         time.Duration
}

// EffectiveProvider returns the normalized active AI provider name.
func (c AIConfig) EffectiveProvider() string {
	if strings.EqualFold(strings.TrimSpace(c.Provider), AIProviderGroq) {
		return AIProviderGroq
	}
	return AIProviderOpenRouter
}

func (c AIConfig) validate() error {
	if !c.Enabled {
		return nil
	}
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	if provider != "" && provider != AIProviderOpenRouter && provider != AIProviderGroq {
		return fmt.Errorf("AI_PROVIDER must be openrouter or groq")
	}
	if provider == AIProviderGroq {
		if strings.TrimSpace(c.GroqAPIKey) == "" {
			return fmt.Errorf("GROQ_API_KEY is required when AI_PROVIDER is groq")
		}
		if strings.TrimSpace(c.GroqModel) == "" {
			return fmt.Errorf("GROQ_AI_MODEL is required when AI_PROVIDER is groq")
		}
	} else {
		if strings.TrimSpace(c.OpenRouterAPIKey) == "" {
			return fmt.Errorf("OPENROUTER_API_KEY is required when DRAWBIT_AI_ENABLED is true")
		}
		if strings.TrimSpace(c.OpenRouterModel) == "" {
			return fmt.Errorf("OPENROUTER_MODEL is required when DRAWBIT_AI_ENABLED is true")
		}
	}
	for _, workflow := range []struct {
		name     string
		settings AIWorkflowConfig
	}{
		{"AI_CANVAS", c.Canvas}, {"AI_PLAYGROUND", c.Playground},
		{"AI_INTERVIEW", c.Interview}, {"AI_DEBRIEF", c.Debrief},
	} {
		if err := c.validateWorkflow(workflow.name, workflow.settings); err != nil {
			return err
		}
	}
	if c.OpenRouterJSONMode != AIJSONModeSchema && c.OpenRouterJSONMode != AIJSONModeObject {
		return fmt.Errorf("OPENROUTER_JSON_MODE must be json_schema or json_object")
	}
	if c.PerAccountPerMinute <= 0 || c.PerAccountPerHour <= 0 || c.GlobalPerMinute <= 0 || c.GlobalConcurrency <= 0 {
		return fmt.Errorf("AI rate and concurrency limits must be positive integers")
	}
	if c.MaxOutputTokensDiagram <= 0 || c.MaxOutputTokensSketch <= 0 || c.MaxOutputTokensNodeDocs <= 0 {
		return fmt.Errorf("AI output token limits must be positive integers")
	}
	if c.RequestDeadline <= 0 || c.ProviderTimeout <= 0 || c.ProviderTimeout >= c.RequestDeadline {
		return fmt.Errorf("AI provider timeout must be positive and shorter than the request deadline")
	}
	return nil
}

const (
	DefaultGroqSTTEndpoint = "https://api.groq.com/openai/v1/audio/transcriptions"
	DefaultGroqSTTModel    = "whisper-large-v3-turbo"
	MaxSTTAudioBytesLimit  = 25 << 20 // 25 MiB Groq free-tier cap
)

// STTConfig holds settings for server-side Groq Whisper speech-to-text transcription.
type STTConfig struct {
	Enabled             bool
	GroqAPIKey          string
	Model               string
	Endpoint            string
	PerAccountPerMinute int
	PerAccountPerDay    int
	GlobalPerMinute     int
	GlobalPerDay        int
	GlobalConcurrency   int
	RequestDeadline     time.Duration
	ProviderTimeout     time.Duration
	MaxAudioBytes       int
}

func (c STTConfig) validate() error {
	if !c.Enabled {
		return nil
	}
	if strings.TrimSpace(c.GroqAPIKey) == "" {
		return fmt.Errorf("GROQ_API_KEY is required when DRAWBIT_STT_ENABLED is true")
	}
	if strings.TrimSpace(c.Model) == "" {
		return fmt.Errorf("GROQ_STT_MODEL is required when DRAWBIT_STT_ENABLED is true")
	}
	if c.PerAccountPerMinute <= 0 || c.PerAccountPerDay <= 0 ||
		c.GlobalPerMinute <= 0 || c.GlobalPerDay <= 0 || c.GlobalConcurrency <= 0 {
		return fmt.Errorf("STT rate and concurrency limits must be positive integers")
	}
	if c.MaxAudioBytes <= 0 || c.MaxAudioBytes > MaxSTTAudioBytesLimit {
		return fmt.Errorf("STT_MAX_AUDIO_BYTES must be between 1 and %d", MaxSTTAudioBytesLimit)
	}
	if c.RequestDeadline <= 0 || c.ProviderTimeout <= 0 || c.ProviderTimeout >= c.RequestDeadline {
		return fmt.Errorf("STT_PROVIDER_TIMEOUT must be positive and shorter than STT_REQUEST_DEADLINE")
	}
	return nil
}

type CORSConfig struct {
	AllowedOrigins []string
}

// Load reads .env if present and constructs the application Config.
func Load() (*Config, error) {
	// Silently ignore if .env does not exist (e.g. in container/production environments).
	_ = godotenv.Load()

	webhookKey, err := loadDodoWebhookKey()
	if err != nil {
		return nil, err
	}
	monthlyCredits, err := strconv.Atoi(getEnv("PLUS_AI_MONTHLY_CREDITS", "10"))
	if err != nil || monthlyCredits < 0 || monthlyCredits > 2147483647 {
		return nil, fmt.Errorf("PLUS_AI_MONTHLY_CREDITS must be a nonnegative PostgreSQL integer")
	}
	canvasEnabled, err := strconv.ParseBool(getEnv("DRAWBIT_CLOUD_CANVAS_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_CLOUD_CANVAS_ENABLED must be a boolean")
	}
	studioPruning, err := strconv.ParseBool(getEnv("DRAWBIT_STUDIO_PRUNING_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_STUDIO_PRUNING_ENABLED must be a boolean")
	}
	aiEnabled, err := strconv.ParseBool(getEnv("DRAWBIT_AI_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_AI_ENABLED must be a boolean")
	}
	nibEnabled, err := strconv.ParseBool(getEnv("DRAWBIT_NIB_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_NIB_ENABLED must be a boolean")
	}
	playgroundEnabled, err := strconv.ParseBool(getEnv("DRAWBIT_PLAYGROUND_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_PLAYGROUND_ENABLED must be a boolean")
	}
	interviewEnabled, err := strconv.ParseBool(getEnv("DRAWBIT_INTERVIEW_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_INTERVIEW_ENABLED must be a boolean")
	}
	aiReasoningEnabled, err := strconv.ParseBool(getEnv("OPENROUTER_REASONING_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("OPENROUTER_REASONING_ENABLED must be a boolean")
	}
	sttEnabled, err := strconv.ParseBool(getEnv("DRAWBIT_STT_ENABLED", "false"))
	if err != nil {
		return nil, fmt.Errorf("DRAWBIT_STT_ENABLED must be a boolean")
	}

	cfg := &Config{
		Server: ServerConfig{
			Port:   getEnv("PORT", "8080"),
			Host:   getEnv("HOST", "0.0.0.0"),
			Env:    getEnv("ENV", "development"),
			AppURL: strings.TrimSpace(getEnv("DODO_APP_BASE_URL", getEnv("APP_URL", "http://localhost:3001"))),
		},
		Database: DatabaseConfig{
			URL:             getEnv("DATABASE_URL", "postgres://postgres:postgres@localhost:5433/drawbit?sslmode=disable"),
			MaxConns:        int32(getEnvAsInt("DB_MAX_CONNS", 25)),
			MinConns:        int32(getEnvAsInt("DB_MIN_CONNS", 5)),
			MaxConnIdleTime: getEnvAsDuration("DB_MAX_CONN_IDLE_TIME", 15*time.Minute),
		},
		Redis: RedisConfig{
			URL: getEnv("REDIS_URL", "redis://localhost:6379/0"),
		},
		Auth: AuthConfig{
			JWTSecret:           getEnv("JWT_SECRET", "dev-jwt-secret-drawbit-super-secure-change-in-prod"),
			JWTIssuer:           getEnv("JWT_ISSUER", "drawbit-backend"),
			AccessTokenTTL:      getEnvAsDuration("ACCESS_TOKEN_TTL", 15*time.Minute),
			RefreshTokenTTL:     getEnvAsDuration("REFRESH_TOKEN_TTL", 30*24*time.Hour),
			GoogleClientID:      strings.TrimSpace(getEnv("GOOGLE_CLIENT_ID", "")),
			BootstrapAdminEmail: strings.ToLower(strings.TrimSpace(getEnv("BOOTSTRAP_ADMIN_EMAIL", ""))),
		},
		Storage: StorageConfig{
			Endpoint:        getEnv("R2_ENDPOINT", ""),
			Region:          getEnv("R2_REGION", "auto"),
			Bucket:          getEnv("R2_BUCKET", "drawbit-storage"),
			AccessKeyID:     getEnv("R2_ACCESS_KEY_ID", ""),
			SecretAccessKey: getEnv("R2_SECRET_ACCESS_KEY", ""),
			PublicURL:       getEnv("R2_PUBLIC_URL", ""),
		},
		Crypto: CryptoConfig{
			StudioPruningEnabled: studioPruning,
			CanvasEnabled:        canvasEnabled,
			AtRestKeyBase64:      getEnv("DRAWBIT_AT_REST_KEY_B64", ""),
			AtRestKeyID:          getEnv("DRAWBIT_AT_REST_KEY_ID", ""),
			AtRestDecryptKeys:    getEnv("DRAWBIT_AT_REST_DECRYPT_KEYS_JSON", ""),
		},
		Billing: BillingConfig{
			APIKey:         billingEnv("DODO_PAYMENTS_API_KEY", "your-dodo-payments-api-key"),
			WebhookKey:     webhookKey,
			MonthlyCredits: monthlyCredits,
			PlusProductID:  billingEnv("DODO_PLUS_PRODUCT_ID", "p_prod_plus_tier"),
			Environment:    strings.TrimSpace(getEnv("DODO_PAYMENTS_ENVIRONMENT", BillingTestMode)),
		},
		AI: AIConfig{
			Enabled:                 aiEnabled,
			NibEnabled:              nibEnabled,
			PlaygroundEnabled:       playgroundEnabled,
			InterviewEnabled:        interviewEnabled,
			Canvas:                  loadAIWorkflow("AI_CANVAS"),
			Playground:              loadAIWorkflow("AI_PLAYGROUND"),
			Interview:               loadAIWorkflow("AI_INTERVIEW"),
			Debrief:                 loadAIWorkflow("AI_DEBRIEF"),
			Provider:                strings.ToLower(strings.TrimSpace(getEnv("AI_PROVIDER", AIProviderOpenRouter))),
			OpenRouterAPIKey:        strings.TrimSpace(getEnv("OPENROUTER_API_KEY", "")),
			OpenRouterModel:         strings.TrimSpace(getEnv("OPENROUTER_MODEL", "")),
			OpenRouterJSONMode:      strings.TrimSpace(getEnv("AI_JSON_MODE", getEnv("OPENROUTER_JSON_MODE", AIJSONModeSchema))),
			OpenRouterBaseURL:       DefaultOpenRouterEndpoint,
			GroqAPIKey:              strings.TrimSpace(getEnv("GROQ_API_KEY", "")),
			GroqModel:               strings.TrimSpace(getEnv("GROQ_AI_MODEL", DefaultGroqAIModel)),
			GroqBaseURL:             DefaultGroqChatEndpoint,
			ReasoningEnabled:        aiReasoningEnabled,
			PerAccountPerMinute:     getEnvAsInt("AI_RATE_LIMIT_PER_MINUTE", 6),
			PerAccountPerHour:       getEnvAsInt("AI_RATE_LIMIT_PER_HOUR", 60),
			GlobalPerMinute:         getEnvAsInt("AI_GLOBAL_RATE_LIMIT_PER_MINUTE", 30),
			GlobalConcurrency:       getEnvAsInt("AI_GLOBAL_CONCURRENCY", 4),
			MaxOutputTokensDiagram:  getEnvAsInt("AI_MAX_TOKENS_DIAGRAM", 2048),
			MaxOutputTokensSketch:   getEnvAsInt("AI_MAX_TOKENS_SKETCH", 2048),
			MaxOutputTokensNodeDocs: getEnvAsInt("AI_MAX_TOKENS_NODE_DOCS", 3072),
			RequestDeadline:         getEnvAsDuration("AI_REQUEST_DEADLINE", 24*time.Second),
			ProviderTimeout:         getEnvAsDuration("AI_PROVIDER_TIMEOUT", 19*time.Second),
		},
		STT: STTConfig{
			Enabled:             sttEnabled,
			GroqAPIKey:          strings.TrimSpace(getEnv("GROQ_API_KEY", "")),
			Model:               strings.TrimSpace(getEnv("GROQ_STT_MODEL", DefaultGroqSTTModel)),
			Endpoint:            DefaultGroqSTTEndpoint,
			PerAccountPerMinute: getEnvAsInt("STT_RATE_LIMIT_PER_MINUTE", 10),
			PerAccountPerDay:    getEnvAsInt("STT_RATE_LIMIT_PER_DAY", 100),
			GlobalPerMinute:     getEnvAsInt("STT_GLOBAL_RATE_LIMIT_PER_MINUTE", 18),
			GlobalPerDay:        getEnvAsInt("STT_GLOBAL_RATE_LIMIT_PER_DAY", 1800),
			GlobalConcurrency:   getEnvAsInt("STT_GLOBAL_CONCURRENCY", 4),
			RequestDeadline:     getEnvAsDuration("STT_REQUEST_DEADLINE", 15*time.Second),
			ProviderTimeout:     getEnvAsDuration("STT_PROVIDER_TIMEOUT", 12*time.Second),
			MaxAudioBytes:       getEnvAsInt("STT_MAX_AUDIO_BYTES", 5<<20),
		},
		CORS: CORSConfig{
			AllowedOrigins: getEnvAsSlice("CORS_ALLOWED_ORIGINS", []string{"http://localhost:3000", "http://localhost:3001"}, ","),
		},
	}

	if cfg.Server.Env == "production" && cfg.Auth.GoogleClientID == "" {
		return nil, fmt.Errorf("GOOGLE_CLIENT_ID is required in production")
	}
	if cfg.Auth.BootstrapAdminEmail != "" {
		parsed, err := mail.ParseAddress(cfg.Auth.BootstrapAdminEmail)
		if err != nil || strings.ToLower(parsed.Address) != cfg.Auth.BootstrapAdminEmail {
			return nil, fmt.Errorf("BOOTSTRAP_ADMIN_EMAIL must be a valid bare email address")
		}
	}

	if err := cfg.Billing.validate(cfg.Server.AppURL); err != nil {
		return nil, err
	}
	if err := cfg.AI.validate(); err != nil {
		return nil, err
	}
	if err := cfg.STT.validate(); err != nil {
		return nil, err
	}
	if _, err := cfg.Crypto.CanvasKeyring(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func loadDodoWebhookKey() ([]byte, error) {
	secret := billingEnv("DODO_PAYMENTS_WEBHOOK_KEY", "your-dodo-webhook-secret")
	if secret == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.Strict().DecodeString(strings.TrimPrefix(secret, "whsec_"))
	if err != nil || len(key) < 24 {
		return nil, fmt.Errorf("DODO_PAYMENTS_WEBHOOK_KEY must be a valid Dodo webhook signing secret")
	}
	return key, nil
}

// Keep existing development .env files with the old sample values usable.
func billingEnv(key, sample string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == sample {
		return ""
	}
	return value
}

// getEnv retrieves an environment variable or returns a default fallback.
func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

// getEnvAsInt retrieves an environment variable as an integer or returns a default fallback.
func getEnvAsInt(key string, fallback int) int {
	valStr := os.Getenv(key)
	if valStr == "" {
		return fallback
	}
	val, err := strconv.Atoi(valStr)
	if err != nil {
		return fallback
	}
	return val
}

// getEnvAsDuration retrieves an environment variable as a time.Duration or returns a default fallback.
func getEnvAsDuration(key string, fallback time.Duration) time.Duration {
	valStr := os.Getenv(key)
	if valStr == "" {
		return fallback
	}
	d, err := time.ParseDuration(valStr)
	if err != nil {
		return fallback
	}
	return d
}

// getEnvAsSlice retrieves a comma-separated environment variable and splits it into a slice.
func getEnvAsSlice(key string, fallback []string, sep string) []string {
	valStr := os.Getenv(key)
	if valStr == "" {
		return fallback
	}
	parts := strings.Split(valStr, sep)
	var result []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
