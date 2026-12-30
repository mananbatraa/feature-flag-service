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
	// SDKRateLimit is the per-SDK-key request rate (requests/second) for
	// the SDK endpoints; 0 disables limiting. SDKRateBurst is the bucket size.
	SDKRateLimit float64
	SDKRateBurst int
	// UsageFlushInterval is how often counted evaluations are written to the
	// store; UsageRetention is how long hourly usage is kept.
	UsageFlushInterval time.Duration
	UsageRetention     time.Duration
	// ScheduleInterval is how often the server looks for scheduled flag
	// changes that are due.
	ScheduleInterval time.Duration
}

// MinUsageRetention leaves room for the longest usage report (30 days).
const MinUsageRetention = 31 * 24 * time.Hour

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
	for _, v := range []struct {
		name, def string
		dst       *time.Duration
	}{
		{"FFS_SSE_HEARTBEAT", "15s", &c.SSEHeartbeat},
		{"FFS_SHUTDOWN_TIMEOUT", "10s", &c.ShutdownTimeout},
		{"FFS_USAGE_FLUSH_INTERVAL", "10s", &c.UsageFlushInterval},
		{"FFS_SCHEDULE_INTERVAL", "1s", &c.ScheduleInterval},
		{"FFS_USAGE_RETENTION", "2160h", &c.UsageRetention},
	} {
		d, err := time.ParseDuration(get(v.name, v.def))
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: must be a positive duration", v.name))
		} else if v.dst == &c.UsageRetention && d < MinUsageRetention {
			errs = append(errs, fmt.Errorf("%s: must be at least %s, to cover the 30-day report", v.name, MinUsageRetention))
		}
		*v.dst = d
	}
	if c.SSEBuffer, err = strconv.Atoi(get("FFS_SSE_BUFFER", "256")); err != nil || c.SSEBuffer <= 0 {
		errs = append(errs, errors.New("FFS_SSE_BUFFER: must be a positive integer"))
	}
	if c.SDKRateLimit, err = strconv.ParseFloat(get("FFS_SDK_RATE_LIMIT", "50"), 64); err != nil || c.SDKRateLimit < 0 {
		errs = append(errs, errors.New("FFS_SDK_RATE_LIMIT: must be a non-negative number (0 disables)"))
	}
	if c.SDKRateBurst, err = strconv.Atoi(get("FFS_SDK_RATE_BURST", "100")); err != nil || c.SDKRateBurst <= 0 {
		errs = append(errs, errors.New("FFS_SDK_RATE_BURST: must be a positive integer"))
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
