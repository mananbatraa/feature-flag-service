// Package config reads server settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Config is the server configuration.
type Config struct {
	Addr            string
	DatabaseURL     string
	AdminTokens     map[string]string // token -> actor name
	StaticDir       string
	BootstrapEnvs   []string
	SeedDemo        bool
	LogLevel        slog.Level
	CORSOrigins     []string
	SSEHeartbeat    time.Duration
	SSEBuffer       int
	ShutdownTimeout time.Duration
}

// Load reads the configuration; getenv is os.Getenv outside tests.
func Load(getenv func(string) string) (Config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	c := Config{
		Addr:        get("FFS_ADDR", ":8080"),
		DatabaseURL: get("DATABASE_URL", ""),
		StaticDir:   get("FFS_STATIC_DIR", ""),
		CORSOrigins: splitList(get("FFS_CORS_ORIGINS", "")),
	}
	c.BootstrapEnvs = splitList(get("FFS_BOOTSTRAP_ENVS", "development,staging,production"))

	var errs []error
	tokens, err := parseTokens(get("FFS_ADMIN_TOKENS", ""))
	if err != nil {
		errs = append(errs, err)
	}
	c.AdminTokens = tokens
	if c.SeedDemo, err = strconv.ParseBool(get("FFS_SEED_DEMO", "false")); err != nil {
		errs = append(errs, fmt.Errorf("FFS_SEED_DEMO: %w", err))
	}
	if err := c.LogLevel.UnmarshalText([]byte(get("FFS_LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, fmt.Errorf("FFS_LOG_LEVEL: %w", err))
	}
	for name, dst := range map[string]*time.Duration{
		"FFS_SSE_HEARTBEAT":    &c.SSEHeartbeat,
		"FFS_SHUTDOWN_TIMEOUT": &c.ShutdownTimeout,
	} {
		def := map[string]string{"FFS_SSE_HEARTBEAT": "15s", "FFS_SHUTDOWN_TIMEOUT": "10s"}[name]
		d, err := time.ParseDuration(get(name, def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: must be a positive duration", name))
		}
		*dst = d
	}
	if c.SSEBuffer, err = strconv.Atoi(get("FFS_SSE_BUFFER", "256")); err != nil || c.SSEBuffer <= 0 {
		errs = append(errs, errors.New("FFS_SSE_BUFFER: must be a positive integer"))
	}
	return c, errors.Join(errs...)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parseTokens reads "name:token,name2:token2". Tokens must be at least 16
// characters so a typo cannot leave the admin API with a guessable password.
func parseTokens(s string) (map[string]string, error) {
	out := map[string]string{}
	if s == "" {
		return nil, errors.New("FFS_ADMIN_TOKENS is required (format name:token,name2:token2)")
	}
	for _, pair := range splitList(s) {
		name, tok, ok := strings.Cut(pair, ":")
		name, tok = strings.TrimSpace(name), strings.TrimSpace(tok)
		if !ok || name == "" || tok == "" {
			return nil, fmt.Errorf("FFS_ADMIN_TOKENS: %q is not name:token", pair)
		}
		if len(tok) < 16 {
			return nil, fmt.Errorf("FFS_ADMIN_TOKENS: token for %q must be at least 16 characters", name)
		}
		if _, dup := out[tok]; dup {
			return nil, fmt.Errorf("FFS_ADMIN_TOKENS: duplicate token for %q", name)
		}
		out[tok] = name
	}
	return out, nil
}
