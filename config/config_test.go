package config

import (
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
