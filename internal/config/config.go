// Package config reads settings from WIDS_* environment variables.
package config

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

// Config of the process.
type Config struct {
	DatabaseURL  string        `env:"DATABASE_URL,required"`
	ListenAddr   string        `env:"LISTEN_ADDR" envDefault:":8080"`
	PublicOrigin string        `env:"PUBLIC_ORIGIN" envDefault:"https://localhost"`
	BlobDir      string        `env:"BLOB_DIR" envDefault:"./data/blobs"`
	SessionTTL   time.Duration `env:"SESSION_TTL" envDefault:"12h"`
	CookieSecure bool          `env:"COOKIE_SECURE" envDefault:"true"`
	LogLevel     string        `env:"LOG_LEVEL" envDefault:"info"`
}

// Load parses the environment.
func Load() (Config, error) {
	var c Config
	if err := env.ParseWithOptions(&c, env.Options{Prefix: "WIDS_"}); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	return c, nil
}

// Level converts LogLevel to slog.Level (defaults to info).
func (c Config) Level() slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(c.LogLevel)); err != nil {
		return slog.LevelInfo
	}
	return l
}

// Origins returns the allowed browser origins: PUBLIC_ORIGIN is a
// comma-separated list; entries are trimmed of spaces and trailing slashes.
func (c Config) Origins() []string {
	var out []string
	for _, o := range strings.Split(c.PublicOrigin, ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			out = append(out, o)
		}
	}
	return out
}
