package auth

import (
	"strings"
	"testing"
)

func TestPINHashAndVerify(t *testing.T) {
	hashed, err := HashPIN("1234")
	if err != nil {
		t.Fatalf("HashPIN: %v", err)
	}
	if !strings.HasPrefix(hashed, "$argon2id$") {
		t.Fatalf("hash = %q, want argon2id format", hashed)
	}
	if strings.Contains(hashed, "1234") {
		t.Fatal("hash must not contain the PIN")
	}
	if !VerifyPIN("1234", hashed) {
		t.Fatal("correct PIN must verify")
	}
	if VerifyPIN("0000", hashed) {
		t.Fatal("wrong PIN must not verify")
	}
	if VerifyPIN("1234", "not-a-hash") {
		t.Fatal("invalid hash must not verify")
	}
	if VerifyPIN("1234", "") {
		t.Fatal("empty hash must not verify")
	}
}

func TestRandomTokensAndSignatures(t *testing.T) {
	a, err := RandomToken(16)
	if err != nil {
		t.Fatalf("RandomToken: %v", err)
	}
	b, err := RandomToken(16)
	if err != nil {
		t.Fatalf("RandomToken: %v", err)
	}
	if a == b || len(a) < 16 {
		t.Fatalf("random tokens are not distinct: %q %q", a, b)
	}
	if HashToken("same") != HashToken("same") || HashToken("a") == HashToken("b") {
		t.Fatal("HashToken is not deterministic")
	}
	hexToken, err := RandomHex(8)
	if err != nil || len(hexToken) != 16 {
		t.Fatalf("RandomHex = %q err=%v", hexToken, err)
	}
	secret := []byte("secret")
	sig := Sign(secret, "value")
	if !VerifySignature(secret, "value", sig) {
		t.Fatal("valid signature must verify")
	}
	if VerifySignature(secret, "other", sig) || VerifySignature([]byte("other"), "value", sig) {
		t.Fatal("signature must bind secret and value")
	}
}
