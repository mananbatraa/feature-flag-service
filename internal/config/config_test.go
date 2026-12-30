package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{"FFS_ADMIN_TOKENS": "alice:0123456789abcdef"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.SSEHeartbeat != 15*time.Second || c.SSEBuffer != 256 || c.LogLevel != slog.LevelInfo {
		t.Fatalf("%+v", c)
	}
	if strings.Join(c.BootstrapEnvs, ",") != "development,staging,production" {
		t.Fatal(c.BootstrapEnvs)
	}
	if c.AdminTokens["0123456789abcdef"] != "alice" {
		t.Fatal(c.AdminTokens)
	}
	if c.ScheduleInterval != time.Second {
		t.Fatalf("schedule interval default: %v", c.ScheduleInterval)
	}
	if c.SDKRateLimit != 50 || c.SDKRateBurst != 100 {
		t.Fatalf("rate limit defaults: %v/%d", c.SDKRateLimit, c.SDKRateBurst)
	}
}

func TestRateLimitConfig(t *testing.T) {
	c, err := Load(env(map[string]string{"FFS_ADMIN_TOKENS": "alice:0123456789abcdef", "FFS_SDK_RATE_LIMIT": "0", "FFS_SDK_RATE_BURST": "7"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.SDKRateLimit != 0 || c.SDKRateBurst != 7 {
		t.Fatalf("%v/%d", c.SDKRateLimit, c.SDKRateBurst)
	}
}

func TestOverrides(t *testing.T) {
	c, err := Load(env(map[string]string{
		"FFS_ADMIN_TOKENS":   "alice:0123456789abcdef, bob:fedcba9876543210",
		"FFS_ADDR":           ":9000",
		"FFS_SSE_HEARTBEAT":  "2s",
		"FFS_CORS_ORIGINS":   "http://localhost:5173, https://x.io",
		"FFS_BOOTSTRAP_ENVS": "dev,prod",
		"FFS_SEED_DEMO":      "true",
		"FFS_LOG_LEVEL":      "debug",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":9000" || c.SSEHeartbeat != 2*time.Second || len(c.CORSOrigins) != 2 || !c.SeedDemo || len(c.AdminTokens) != 2 || c.LogLevel != slog.LevelDebug {
		t.Fatalf("%+v", c)
	}
}

func TestErrors(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"missing tokens": {},
		"short token":    {"FFS_ADMIN_TOKENS": "a:short"},
		"bad pair":       {"FFS_ADMIN_TOKENS": "justatoken0123456789"},
		"dup token":      {"FFS_ADMIN_TOKENS": "a:0123456789abcdef,b:0123456789abcdef"},
		"bad duration":   {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_SSE_HEARTBEAT": "soon"},
		"bad flush":      {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_USAGE_FLUSH_INTERVAL": "0s"},
		"bad schedule":   {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_SCHEDULE_INTERVAL": "-1s"},
		"low retention":  {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_USAGE_RETENTION": "24h"},
		"bad buffer":     {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_SSE_BUFFER": "-1"},
		"bad bool":       {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_SEED_DEMO": "maybe"},
		"negative rate":  {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_SDK_RATE_LIMIT": "-1"},
		"bad burst":      {"FFS_ADMIN_TOKENS": "a:0123456789abcdef", "FFS_SDK_RATE_BURST": "0"},
	} {
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
