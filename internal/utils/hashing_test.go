package utils

import (
	"testing"

	"EverythingSuckz/fsb/config"
)

func TestPackFileHashProperties(t *testing.T) {
	oldLength := config.ValueOf.HashLength
	oldSecret := config.ValueOf.HashSecret
	oldToken := config.ValueOf.BotToken
	oldHash := config.ValueOf.ApiHash
	defer func() {
		config.ValueOf.HashLength = oldLength
		config.ValueOf.HashSecret = oldSecret
		config.ValueOf.BotToken = oldToken
		config.ValueOf.ApiHash = oldHash
	}()

	config.ValueOf.HashLength = 12
	config.ValueOf.HashSecret = "secret-a"
	config.ValueOf.BotToken = "token"
	config.ValueOf.ApiHash = "api-hash"

	first := PackFile(1, "file.txt", 100, "text/plain", 42)
	second := PackFile(1, "file.txt", 100, "text/plain", 42)
	if first != second {
		t.Fatal("same input must produce the same hash")
	}

	otherMessage := PackFile(2, "file.txt", 100, "text/plain", 42)
	if first == otherMessage {
		t.Fatal("message ID must change the hash")
	}

	config.ValueOf.HashSecret = "secret-b"
	otherSecret := PackFile(1, "file.txt", 100, "text/plain", 42)
	if first == otherSecret {
		t.Fatal("secret must change the hash")
	}

	short := GetShortHash(first)
	if len(short) != 12 {
		t.Fatalf("short hash length = %d, want 12", len(short))
	}
	if !IsValidHash(short) {
		t.Fatal("generated hash must be valid")
	}
	if IsValidHash("short") {
		t.Fatal("wrong length must be invalid")
	}
	if IsValidHash("zzzzzzzzzzzz") {
		t.Fatal("non-hex characters must be invalid")
	}
	if !CheckHash(short, first) {
		t.Fatal("matching hash must pass")
	}
	if CheckHash(short, otherSecret) {
		t.Fatal("different hash must fail")
	}
	if CheckHash("000000000000", first) {
		t.Fatal("wrong hash must fail")
	}
}

func TestPackFileFallbackKey(t *testing.T) {
	oldSecret := config.ValueOf.HashSecret
	oldToken := config.ValueOf.BotToken
	oldHash := config.ValueOf.ApiHash
	defer func() {
		config.ValueOf.HashSecret = oldSecret
		config.ValueOf.BotToken = oldToken
		config.ValueOf.ApiHash = oldHash
	}()

	config.ValueOf.HashSecret = ""
	config.ValueOf.BotToken = "token-a"
	config.ValueOf.ApiHash = "api-hash"
	first := PackFile(1, "a", 1, "text/plain", 1)

	config.ValueOf.BotToken = "token-b"
	second := PackFile(1, "a", 1, "text/plain", 1)
	if first == second {
		t.Fatal("fallback key must change with the bot token")
	}
}
