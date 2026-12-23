package config

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Port               string
	DatabaseUrl        string
	RedisUrl           string
	JWTSecret           string
	JWTSecretPrevious   string
	EncryptionKey       string
	EncryptionKeys      string
	FrontendURL         string
	PublicURL          string
	IsCloud            bool
	RateLimitPerMinute int64
	WatchtowerURL      string
	WatchtowerToken     string
	TemplateLibraryURL  string
	WebhookAllowedPorts string
	SystemSMTPHost      string
	SystemSMTPPort      int
	SystemSMTPUser      string
	SystemSMTPPassword  string
	SystemSMTPFrom      string
}

func Load() Config {
	frontendURL := strings.TrimRight(getEnv("FRONTEND_URL", ""), "/")
	publicURL := strings.TrimRight(getEnv("PUBLIC_URL", ""), "/")

	isCloud := resolveCloud()

	return Config{
		Port:               getEnv("PORT", "8080"),
		DatabaseUrl:        getEnv("DATABASE_URL", ""),
		RedisUrl:           getEnv("REDIS_URL", ""),
		JWTSecret:           getEnv("JWT_SECRET", ""),
		JWTSecretPrevious:   strings.TrimSpace(getEnv("JWT_SECRET_PREVIOUS", "")),
		EncryptionKey:       strings.TrimSpace(getEnv("ENCRYPTION_KEY", "")),
		EncryptionKeys:      strings.TrimSpace(getEnv("ENCRYPTION_KEYS", "")),
		FrontendURL:         frontendURL,
		PublicURL:          publicURL,
		IsCloud:            isCloud,
		RateLimitPerMinute: getEnvInt64("RATE_LIMIT_PER_MINUTE", 600),
		WatchtowerURL:      strings.TrimSpace(getEnv("SENDDOCK_WATCHTOWER_URL", "")),
		WatchtowerToken:     strings.TrimSpace(getEnv("SENDDOCK_WATCHTOWER_TOKEN", "")),
		TemplateLibraryURL:  resolveTemplateLibraryURL(),
		WebhookAllowedPorts: strings.TrimSpace(getEnv("WEBHOOK_ALLOWED_PORTS", "80,443")),
		SystemSMTPHost:      strings.TrimSpace(getEnv("SYSTEM_SMTP_HOST", "")),
		SystemSMTPPort:      int(getEnvInt64("SYSTEM_SMTP_PORT", 587)),
		SystemSMTPUser:      strings.TrimSpace(getEnv("SYSTEM_SMTP_USER", "")),
		SystemSMTPPassword:  getEnv("SYSTEM_SMTP_PASSWORD", ""),
		SystemSMTPFrom:      strings.TrimSpace(getEnv("SYSTEM_SMTP_FROM", "")),
	}
}

func getEnvInt64(key string, fallback int64) int64 {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		slog.Warn("invalid environment value, using default", "key", key, "value", value, "default", fallback)
		return fallback
	}
	return n
}

func (c Config) IsSelfHosted() bool {
	return !c.IsCloud
}

func (c Config) DeploymentModeName() string {
	if c.IsCloud {
		return "cloud"
	}
	return "self-hosted"
}

func resolveCloud() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CLOUD"))) {
	case "true", "1", "yes":
		return true
	}
	return false
}

func resolveTemplateLibraryURL() string {
	const defaultURL = "https://raw.githubusercontent.com/SendDock/senddock-templates/main/index.json"
	raw, ok := os.LookupEnv("TEMPLATE_LIBRARY_URL")
	if !ok {
		return defaultURL
	}
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "", "off", "disabled", "false":
		return ""
	}
	return trimmed
}

func getEnv(key, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}
