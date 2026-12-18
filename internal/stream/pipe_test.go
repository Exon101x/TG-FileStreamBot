package stream

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"testing"

	"github.com/gotd/td/tg"
)

func TestDecryptCDNChunk(t *testing.T) {
	key := bytes.Repeat([]byte{1}, 32)
	iv := bytes.Repeat([]byte{2}, 16)
	offset := int64(65536)
	plaintext := []byte("0123456789abcdef0123456789abcdef")

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	encryptIV := append([]byte(nil), iv...)
	binary.BigEndian.PutUint32(encryptIV[len(encryptIV)-4:], uint32(offset/16))
	ciphertext := make([]byte, len(plaintext))
	cipher.NewCTR(block, encryptIV).XORKeyStream(ciphertext, plaintext)

	redirect := &tg.UploadFileCDNRedirect{
		EncryptionKey: key,
		EncryptionIv:  iv,
	}
	got, err := decryptCDNChunk(ciphertext, offset, redirect)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted = %q, want %q", got, plaintext)
	}
	if _, err := decryptCDNChunk(ciphertext, 1, redirect); err == nil {
		t.Fatal("unaligned offset must fail")
	}
}

func TestCalculateBlockSize(t *testing.T) {
	cases := []struct {
		start, end, want int64
	}{
		{0, 100, 64 * 1024},
		{0, 1024*1024 - 1, 256 * 1024},
		{0, 8*1024*1024 - 1, 512 * 1024},
		{0, 64*1024*1024 - 1, 1024 * 1024},
	}
	for _, tc := range cases {
		if got := calculateBlockSize(tc.start, tc.end); got != tc.want {
			t.Fatalf("calculateBlockSize(%d, %d) = %d, want %d", tc.start, tc.end, got, tc.want)
		}
	}
}
