// Package config loads runtime settings from environment variables.
// Secrets such as the database password live only in DB_URL, never in code.
//
// For local development the variables come from the repository's .env file
// (see LoadDotEnv); in production they are set by the hosting platform.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	DBURL          string
	Port           string
	AllowedOrigins []string

	// NtfyURL is the ntfy server (default https://ntfy.sh); NtfyTopic is the
	// topic new-order notifications are posted to. An empty topic disables them.
	NtfyURL   string
	NtfyTopic string

	// ExpirySweepInterval is how often the background sweeper runs.
	ExpirySweepInterval time.Duration
}

// LoadDotEnv reads the nearest .env file, looking in the current directory and
// then up to four parent directories (the server is usually started from
// backend/ and tests run from backend/internal/<pkg>, while .env lives at the
// repository root). Variables already set in the environment win.
// A missing file is not an error: production has no .env.
func LoadDotEnv() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for range 5 {
		p := filepath.Join(dir, ".env")
		if _, err := os.Stat(p); err == nil {
			return p, godotenv.Load(p)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", nil
}

// Load reads the configuration from the environment.
func Load() (Config, error) {
	cfg := Config{
		DBURL:     os.Getenv("DB_URL"),
		Port:      os.Getenv("PORT"),
		NtfyURL:   strings.TrimRight(os.Getenv("NTFY_URL"), "/"),
		NtfyTopic: strings.TrimSpace(os.Getenv("NTFY_TOPIC")),
	}
	if cfg.DBURL == "" {
		return Config{}, errors.New("DB_URL is required")
	}
	if cfg.Port == "" {
		cfg.Port = "8080"
	}
	if cfg.NtfyURL == "" {
		cfg.NtfyURL = "https://ntfy.sh"
	}
	for _, o := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, o)
		}
	}

	cfg.ExpirySweepInterval = time.Minute
	if v := os.Getenv("EXPIRY_SWEEP_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("EXPIRY_SWEEP_INTERVAL must be a positive duration such as 1m, got %q", v)
		}
		cfg.ExpirySweepInterval = d
	}
	return cfg, nil
}
