package config

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
)

func TestSetupEnvVarsFlagsAndMultiTokens(t *testing.T) {
	t.Setenv("API_ID", "12345")
	t.Setenv("API_HASH", "api-hash")
	t.Setenv("BOT_TOKEN", "bot-token")
	t.Setenv("LOG_CHANNEL", "-100123456")
	t.Setenv("HOST", "http://example.test")
	t.Setenv("PORT", "8080")
	t.Setenv("DEV", "true")
	t.Setenv("USE_SESSION_FILE", "true")
	t.Setenv("USE_PUBLIC_IP", "false")
	t.Setenv("ALLOWED_USERS", "1, 2 ,3")
	t.Setenv("MULTI_TOKEN_TXT_FILE", "/tmp/tokens.txt")
	t.Setenv("MULTI_TOKEN1", "")
	t.Setenv("MULTI_TOKEN10", "token-ten")
	t.Setenv("MULTI_TOKEN2", "token-two")

	cmd := &cobra.Command{Use: "test"}
	SetFlagsFromConfig(cmd)
	for flag, value := range map[string]string{
		"dev":              "false",
		"use-session-file": "false",
		"log-channel":      "-100987654",
		"port":             "8123",
	} {
		if err := cmd.Flags().Set(flag, value); err != nil {
			t.Fatalf("set flag %s: %v", flag, err)
		}
	}

	c := &config{}
	c.setupEnvVars(zap.NewNop(), cmd)

	if c.Dev {
		t.Fatal("--dev=false must override DEV=true")
	}
	if c.UseSessionFile {
		t.Fatal("--use-session-file=false must override USE_SESSION_FILE=true")
	}
	if c.LogChannelID != -100987654 {
		t.Fatalf("log channel = %d, want -100987654", c.LogChannelID)
	}
	if c.Port != 8123 {
		t.Fatalf("port = %d, want 8123", c.Port)
	}
	if c.Host != "http://example.test" {
		t.Fatalf("host = %q", c.Host)
	}
	wantUsers := allowedUsers{1, 2, 3}
	if !reflect.DeepEqual(c.AllowedUsers, wantUsers) {
		t.Fatalf("allowed users = %v, want %v", c.AllowedUsers, wantUsers)
	}
	wantTokens := []string{"token-two", "token-ten"}
	if !reflect.DeepEqual(c.MultiTokens, wantTokens) {
		t.Fatalf("multi tokens = %v, want %v", c.MultiTokens, wantTokens)
	}
}

func TestAutoHostUsesHostPort(t *testing.T) {
	t.Setenv("API_ID", "12345")
	t.Setenv("API_HASH", "api-hash")
	t.Setenv("BOT_TOKEN", "bot-token")
	t.Setenv("LOG_CHANNEL", "-100123456")
	t.Setenv("HOST", "")
	t.Setenv("PORT", "8080")
	t.Setenv("HOST_PORT", "9000")
	t.Setenv("USE_PUBLIC_IP", "false")

	cmd := &cobra.Command{Use: "test"}
	SetFlagsFromConfig(cmd)
	c := &config{}
	c.setupEnvVars(zap.NewNop(), cmd)

	if !strings.HasSuffix(c.Host, ":9000") {
		t.Fatalf("host = %q, want suffix :9000", c.Host)
	}
	if c.PublicPort() != 9000 {
		t.Fatalf("public port = %d, want 9000", c.PublicPort())
	}
	if fallback := (&config{Port: 8080}); fallback.PublicPort() != 8080 {
		t.Fatalf("fallback public port = %d, want 8080", fallback.PublicPort())
	}
}

func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("API_ID", "12345")
	t.Setenv("API_HASH", "api-hash")
	t.Setenv("BOT_TOKEN", "bot-token")
	t.Setenv("LOG_CHANNEL", "-100123456")
	t.Setenv("HOST", "https://example.test")
	t.Setenv("PORT", "8080")
	t.Setenv("USE_PUBLIC_IP", "false")
}

func validTestConfig() *config {
	return &config{
		ApiID:                12345,
		ApiHash:              "api-hash",
		BotToken:             "bot-token",
		LogChannelID:         123456,
		Port:                 8080,
		Host:                 "https://example.test",
		HashLength:           12,
		DBPath:               "sessions/fsb.db",
		AdminEnabled:         true,
		AdminListen:          "127.0.0.1:9090",
		RateLimitGlobalRPS:   100,
		RateLimitGlobalBurst: 200,
		RateLimitIPRPS:       10,
		RateLimitIPBurst:     20,
		MaxActiveStreams:     64,
		MaxStreamsPerIP:      8,
		StreamConcurrency:    4,
		StreamBufferCount:    8,
		StreamTimeoutSec:     30,
		StreamMaxRetries:     3,
		StreamCacheSizeMB:    64,
		StreamCacheTTLSec:    600,
	}
}

func TestValidateAcceptsValidConfig(t *testing.T) {
	c := validTestConfig()
	c.TrustedProxies = []string{" 10.0.0.0/8 ", "::1", ""}
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	wantProxies := []string{"10.0.0.0/8", "::1"}
	if !reflect.DeepEqual(c.TrustedProxies, wantProxies) {
		t.Fatalf("trusted proxies = %v, want %v", c.TrustedProxies, wantProxies)
	}

	c = validTestConfig()
	c.HostPort = 9000
	c.HashLength = 8
	c.LinkDefaultTTL = 0
	c.StreamConcurrency = 32
	c.StreamBufferCount = 64
	c.StreamTimeoutSec = 600
	c.StreamMaxRetries = 10
	c.StreamCacheSizeMB = 0
	c.StreamCacheTTLSec = 0
	if err := c.Validate(); err != nil {
		t.Fatalf("boundary values must pass: %v", err)
	}
}

func TestValidateRejectsInvalidValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*config)
		want   string
	}{
		{"api id", func(c *config) { c.ApiID = 0 }, "API_ID"},
		{"api hash", func(c *config) { c.ApiHash = " " }, "API_HASH"},
		{"bot token", func(c *config) { c.BotToken = "" }, "BOT_TOKEN"},
		{"log channel", func(c *config) { c.LogChannelID = 0 }, "LOG_CHANNEL"},
		{"port low", func(c *config) { c.Port = 0 }, "PORT"},
		{"port high", func(c *config) { c.Port = 65536 }, "PORT"},
		{"host port", func(c *config) { c.HostPort = -1 }, "HOST_PORT"},
		{"host scheme", func(c *config) { c.Host = "ftp://example.test" }, "HOST"},
		{"host missing", func(c *config) { c.Host = "https://" }, "HOST"},
		{"host path", func(c *config) { c.Host = "https://example.test/app" }, "HOST"},
		{"host query", func(c *config) { c.Host = "https://example.test?x=1" }, "HOST"},
		{"host user", func(c *config) { c.Host = "https://user:pass@example.test" }, "HOST"},
		{"hash length low", func(c *config) { c.HashLength = 7 }, "HASH_LENGTH"},
		{"hash length high", func(c *config) { c.HashLength = 33 }, "HASH_LENGTH"},
		{"db path", func(c *config) { c.DBPath = " " }, "DB_PATH"},
		{"link ttl", func(c *config) { c.LinkDefaultTTL = -1 }, "LINK_DEFAULT_TTL"},
		{"allowed users", func(c *config) { c.AllowedUsers = allowedUsers{0} }, "ALLOWED_USERS"},
		{"owner ids", func(c *config) { c.OwnerIDs = allowedUsers{-1} }, "OWNER_IDS"},
		{"admin ids", func(c *config) { c.AdminIDs = allowedUsers{0} }, "ADMIN_IDS"},
		{"daily links", func(c *config) { c.DefaultDailyLinks = -1 }, "DEFAULT_DAILY_LINKS"},
		{"daily bytes", func(c *config) { c.DefaultDailyBytes = -1 }, "DEFAULT_DAILY_BYTES"},
		{"admin listen format", func(c *config) { c.AdminListen = "localhost" }, "ADMIN_LISTEN"},
		{"admin listen port", func(c *config) { c.AdminListen = "127.0.0.1:70000" }, "ADMIN_LISTEN"},
		{"trusted proxy name", func(c *config) { c.TrustedProxies = []string{"proxy.local"} }, "TRUSTED_PROXIES"},
		{"trusted proxy cidr", func(c *config) { c.TrustedProxies = []string{"10.0.0.0/99"} }, "TRUSTED_PROXIES"},
		{"global rps", func(c *config) { c.RateLimitGlobalRPS = 0 }, "RATE_LIMIT_GLOBAL_RPS"},
		{"global rps nan", func(c *config) { c.RateLimitGlobalRPS = math.NaN() }, "RATE_LIMIT_GLOBAL_RPS"},
		{"ip rps", func(c *config) { c.RateLimitIPRPS = -1 }, "RATE_LIMIT_IP_RPS"},
		{"global burst", func(c *config) { c.RateLimitGlobalBurst = 0 }, "RATE_LIMIT_GLOBAL_BURST"},
		{"ip burst", func(c *config) { c.RateLimitIPBurst = 0 }, "RATE_LIMIT_IP_BURST"},
		{"max active", func(c *config) { c.MaxActiveStreams = 0 }, "MAX_ACTIVE_STREAMS"},
		{"max per ip", func(c *config) { c.MaxStreamsPerIP = 0 }, "MAX_STREAMS_PER_IP"},
		{"concurrency low", func(c *config) { c.StreamConcurrency = 0 }, "STREAM_CONCURRENCY"},
		{"concurrency high", func(c *config) { c.StreamConcurrency = 33 }, "STREAM_CONCURRENCY"},
		{"buffer low", func(c *config) { c.StreamBufferCount = 0 }, "STREAM_BUFFER_COUNT"},
		{"buffer high", func(c *config) { c.StreamBufferCount = 65 }, "STREAM_BUFFER_COUNT"},
		{"timeout low", func(c *config) { c.StreamTimeoutSec = 0 }, "STREAM_TIMEOUT_SEC"},
		{"timeout high", func(c *config) { c.StreamTimeoutSec = 601 }, "STREAM_TIMEOUT_SEC"},
		{"retries low", func(c *config) { c.StreamMaxRetries = 0 }, "STREAM_MAX_RETRIES"},
		{"retries high", func(c *config) { c.StreamMaxRetries = 11 }, "STREAM_MAX_RETRIES"},
		{"cache size low", func(c *config) { c.StreamCacheSizeMB = -1 }, "STREAM_CACHE_SIZE_MB"},
		{"cache size high", func(c *config) { c.StreamCacheSizeMB = 4097 }, "STREAM_CACHE_SIZE_MB"},
		{"cache ttl low", func(c *config) { c.StreamCacheTTLSec = -1 }, "STREAM_CACHE_TTL_SEC"},
		{"cache ttl high", func(c *config) { c.StreamCacheTTLSec = 86401 }, "STREAM_CACHE_TTL_SEC"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validTestConfig()
			tc.mutate(c)
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate passed, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
}

func TestValidateReportsMultipleProblems(t *testing.T) {
	c := validTestConfig()
	c.Port = 0
	c.HashLength = 1
	err := c.Validate()
	if err == nil {
		t.Fatal("Validate passed, want error")
	}
	for _, want := range []string{"PORT", "HASH_LENGTH"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Validate error = %q, want substring %q", err.Error(), want)
		}
	}
}

func TestSetupEnvVarsTrimsHostAndSetsDefaults(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("HOST", "https://example.test/")

	cmd := &cobra.Command{Use: "test"}
	SetFlagsFromConfig(cmd)
	if got := cmd.Flags().Lookup("hash-length").DefValue; got != "12" {
		t.Fatalf("hash-length default = %q, want 12", got)
	}
	c := &config{}
	if err := c.setupEnvVars(zap.NewNop(), cmd); err != nil {
		t.Fatalf("setupEnvVars: %v", err)
	}
	if c.Host != "https://example.test" {
		t.Fatalf("host = %q, want trimmed URL", c.Host)
	}
	if c.DBPath != "sessions/fsb.db" {
		t.Fatalf("DBPath = %q", c.DBPath)
	}
	if c.HashLength != 12 {
		t.Fatalf("HashLength = %d, want 12", c.HashLength)
	}
	if c.LinkDefaultTTL != 0 {
		t.Fatalf("LinkDefaultTTL = %s, want 0s", c.LinkDefaultTTL)
	}
	if !c.AdminEnabled {
		t.Fatal("AdminEnabled default must be true")
	}
}

func TestSetupEnvVarsLoadsSecretFiles(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("API_HASH", "")
	t.Setenv("BOT_TOKEN", "")
	t.Setenv("HASH_SECRET", "env-secret")
	t.Setenv("USER_SESSION", "env-session")
	t.Setenv("ADMIN_API_TOKEN", "env-admin-token")

	dir := t.TempDir()
	writeSecret := func(name, value string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatalf("write secret %s: %v", name, err)
		}
		return path
	}
	t.Setenv("API_HASH_FILE", writeSecret("api_hash", "file-hash\n"))
	t.Setenv("BOT_TOKEN_FILE", writeSecret("bot_token", "file-token\n"))
	t.Setenv("HASH_SECRET_FILE", writeSecret("hash_secret", "file-secret\n"))
	t.Setenv("USER_SESSION_FILE", writeSecret("user_session", "file-session\n"))
	t.Setenv("ADMIN_API_TOKEN_FILE", writeSecret("admin_token", "file-admin-token\n"))

	cmd := &cobra.Command{Use: "test"}
	SetFlagsFromConfig(cmd)
	c := &config{}
	if err := c.setupEnvVars(zap.NewNop(), cmd); err != nil {
		t.Fatalf("setupEnvVars: %v", err)
	}

	checks := map[string]struct{ got, want string }{
		"ApiHash":       {c.ApiHash, "file-hash"},
		"BotToken":      {c.BotToken, "file-token"},
		"HashSecret":    {c.HashSecret, "file-secret"},
		"UserSession":   {c.UserSession, "file-session"},
		"AdminAPIToken": {c.AdminAPIToken, "file-admin-token"},
	}
	for name, check := range checks {
		if check.got != check.want {
			t.Fatalf("%s = %q, want %q", name, check.got, check.want)
		}
	}
	c.LogChannelID = normalizeLogChannelID(zap.NewNop(), c.LogChannelID)
	if err := c.Validate(); err != nil {
		t.Fatalf("Validate after secret files: %v", err)
	}
}

func TestSetupEnvVarsSecretFileErrors(t *testing.T) {
	setRequiredEnv(t)
	cmd := &cobra.Command{Use: "test"}
	SetFlagsFromConfig(cmd)

	t.Run("missing file", func(t *testing.T) {
		t.Setenv("BOT_TOKEN_FILE", filepath.Join(t.TempDir(), "missing"))
		c := &config{}
		err := c.setupEnvVars(zap.NewNop(), cmd)
		if err == nil || !strings.Contains(err.Error(), "BOT_TOKEN_FILE") {
			t.Fatalf("setupEnvVars error = %v, want BOT_TOKEN_FILE error", err)
		}
	})

	t.Run("empty file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "empty")
		if err := os.WriteFile(path, []byte(" \n"), 0o600); err != nil {
			t.Fatalf("write empty secret: %v", err)
		}
		t.Setenv("HASH_SECRET_FILE", path)
		c := &config{}
		err := c.setupEnvVars(zap.NewNop(), cmd)
		if err == nil || !strings.Contains(err.Error(), "HASH_SECRET_FILE") || !strings.Contains(err.Error(), "empty") {
			t.Fatalf("setupEnvVars error = %v, want empty HASH_SECRET_FILE error", err)
		}
	})
}

func TestSetupEnvVarsReturnsParseError(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("API_ID", "")
	cmd := &cobra.Command{Use: "test"}
	SetFlagsFromConfig(cmd)
	c := &config{}
	if err := c.setupEnvVars(zap.NewNop(), cmd); err == nil {
		t.Fatal("setupEnvVars must return a parse error for missing API_ID")
	}
}

func TestNormalizeLogChannelID(t *testing.T) {
	cases := []struct {
		in   int64
		want int64
	}{
		{-1001234567890, 1234567890},
		{100123456, 100123456},
		{123100456, 123100456},
		{-123456, -123456},
	}
	for _, tc := range cases {
		if got := normalizeLogChannelID(zap.NewNop(), tc.in); got != tc.want {
			t.Fatalf("normalizeLogChannelID(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
