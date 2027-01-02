package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

// Config holds all application configuration and operational tuning loaded from environment variables.
type Config struct {
	AppEnv  string
	AppPort string

	// Supabase PostgreSQL
	DatabaseURL string

	// Firebase Admin SDK, Firestore & Membership Cache
	FirebaseProjectID       string
	FirebaseCredentialsFile string
	FirebaseCredentialsJSON string
	MemberCacheTTL          time.Duration

	// Resend Email & OTP Authentication
	ResendAPIKey            string
	ResendFromEmail         string
	OTPSecret               string
	OTPTTL                  time.Duration
	OTPResendCooldown       time.Duration
	CodePepper              string
	RoutineCodeRotationDays int

	// CORS
	CORSAllowedOrigins []string

	// Gemini AI Auditor & 1Q Forecaster
	AIProvider             string
	GeminiAPIKey           string
	AIModel                string
	AITimeout              time.Duration
	AIMaxRetries           int
	AIRulesDir             string
	AIRulesVersion         string
	ForecastHorizonDays    int
	AIAnomalyRiskThreshold int
	AIKeyEncryptionKey     string
	AIAllowLocalURLs       bool
}

// Load reads .env (if present) and parses configuration with sensible defaults for development.
func Load() (*Config, error) {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		// Non-fatal: environment variables may be injected directly by runtime.
	}

	cfg := &Config{
		AppEnv:  getEnv("APP_ENV", "development"),
		AppPort: getEnv("PORT", getEnv("APP_PORT", "8080")),

		DatabaseURL: strings.TrimSpace(os.Getenv("DATABASE_URL")),

		FirebaseProjectID:       strings.TrimSpace(os.Getenv("FIREBASE_PROJECT_ID")),
		FirebaseCredentialsFile: getEnv("FIREBASE_CREDENTIALS_FILE", "./secrets/firebase-service-account.json"),
		FirebaseCredentialsJSON: strings.TrimSpace(os.Getenv("FIREBASE_CREDENTIALS_JSON")),

		ResendAPIKey:    strings.TrimSpace(os.Getenv("RESEND_API_KEY")),
		ResendFromEmail: getEnv("RESEND_FROM_EMAIL", "no-reply@aruna.org"),
		OTPSecret:       strings.TrimSpace(os.Getenv("OTP_SECRET")),
		CodePepper:      strings.TrimSpace(os.Getenv("CODE_PEPPER")),

		AIProvider:         getEnv("AI_PROVIDER", "gemini"),
		GeminiAPIKey:       strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		AIModel:            getEnv("AI_MODEL", "gemini-2.5-flash"),
		AIRulesDir:         getEnv("AI_RULES_DIR", "./internal/ai/rules"),
		AIRulesVersion:     getEnv("AI_RULES_VERSION", "v1.0.0"),
		AIKeyEncryptionKey: strings.TrimSpace(os.Getenv("AI_KEY_ENCRYPTION_KEY")),
		AIAllowLocalURLs:   strings.EqualFold(strings.TrimSpace(os.Getenv("AI_ALLOW_LOCAL_URLS")), "true"),

		CORSAllowedOrigins: parseCSVEnv("CORS_ALLOWED_ORIGINS", []string{
			"http://localhost:5173",
			"http://127.0.0.1:5173",
			"http://localhost:3000",
			"http://127.0.0.1:3000",
		}),
	}

	cacheTTLSeconds, err := getEnvInt("MEMBER_CACHE_TTL_SECONDS", 60)
	if err != nil {
		return nil, err
	}
	if cacheTTLSeconds < 0 {
		return nil, fmt.Errorf("MEMBER_CACHE_TTL_SECONDS must be >= 0")
	}
	cfg.MemberCacheTTL = time.Duration(cacheTTLSeconds) * time.Second

	otpTTLSeconds, err := getEnvInt("OTP_TTL_SECONDS", 300)
	if err != nil {
		return nil, err
	}
	if otpTTLSeconds <= 0 {
		return nil, fmt.Errorf("OTP_TTL_SECONDS must be > 0")
	}
	cfg.OTPTTL = time.Duration(otpTTLSeconds) * time.Second

	otpCooldownSeconds, err := getEnvInt("OTP_RESEND_COOLDOWN_SECONDS", 60)
	if err != nil {
		return nil, err
	}
	if otpCooldownSeconds < 0 {
		return nil, fmt.Errorf("OTP_RESEND_COOLDOWN_SECONDS must be >= 0")
	}
	cfg.OTPResendCooldown = time.Duration(otpCooldownSeconds) * time.Second

	rotationDays, err := getEnvInt("ROUTINE_CODE_ROTATION_DAYS", 7)
	if err != nil {
		return nil, err
	}
	if rotationDays <= 0 {
		return nil, fmt.Errorf("ROUTINE_CODE_ROTATION_DAYS must be > 0")
	}
	cfg.RoutineCodeRotationDays = rotationDays

	aiTimeoutSeconds, err := getEnvInt("AI_TIMEOUT_SECONDS", 45)
	if err != nil {
		return nil, err
	}
	if aiTimeoutSeconds <= 0 {
		return nil, fmt.Errorf("AI_TIMEOUT_SECONDS must be > 0")
	}
	cfg.AITimeout = time.Duration(aiTimeoutSeconds) * time.Second

	aiMaxRetries, err := getEnvInt("AI_MAX_RETRIES", 2)
	if err != nil {
		return nil, err
	}
	if aiMaxRetries < 0 {
		return nil, fmt.Errorf("AI_MAX_RETRIES must be >= 0")
	}
	cfg.AIMaxRetries = aiMaxRetries

	forecastHorizonDays, err := getEnvInt("FORECAST_HORIZON_DAYS", 90)
	if err != nil {
		return nil, err
	}
	if forecastHorizonDays <= 0 {
		return nil, fmt.Errorf("FORECAST_HORIZON_DAYS must be > 0")
	}
	cfg.ForecastHorizonDays = forecastHorizonDays

	anomalyThreshold, err := getEnvInt("AI_ANOMALY_RISK_THRESHOLD", 70)
	if err != nil {
		return nil, err
	}
	if anomalyThreshold < 0 || anomalyThreshold > 100 {
		return nil, fmt.Errorf("AI_ANOMALY_RISK_THRESHOLD must be between 0 and 100")
	}
	cfg.AIAnomalyRiskThreshold = anomalyThreshold

	return cfg, nil
}

// ValidateProduction checks required secrets when running in production.
func (c *Config) ValidateProduction() error {
	if c.AppEnv != "production" {
		return nil
	}

	var missing []string
	if c.DatabaseURL == "" {
		missing = append(missing, "DATABASE_URL")
	}
	if c.FirebaseProjectID == "" {
		missing = append(missing, "FIREBASE_PROJECT_ID")
	}
	if c.FirebaseCredentialsJSON == "" && c.FirebaseCredentialsFile == "" {
		missing = append(missing, "FIREBASE_CREDENTIALS_JSON (or FIREBASE_CREDENTIALS_FILE)")
	}
	if c.ResendAPIKey == "" {
		missing = append(missing, "RESEND_API_KEY")
	}
	if c.OTPSecret == "" && c.CodePepper == "" {
		missing = append(missing, "OTP_SECRET (or CODE_PEPPER)")
	}
	if strings.EqualFold(c.ResendFromEmail, "onboarding@resend.dev") {
		return fmt.Errorf("RESEND_FROM_EMAIL must use a verified domain in production, not onboarding@resend.dev")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required production env vars: %s", strings.Join(missing, ", "))
	}
	return nil
}

func getEnv(key, fallback string) string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback
	}
	return val
}

func getEnvInt(key string, fallback int) (int, error) {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid integer: %w", key, err)
	}
	return parsed, nil
}

func parseCSVEnv(key string, fallback []string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimRight(strings.TrimSpace(p), "/")
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}
