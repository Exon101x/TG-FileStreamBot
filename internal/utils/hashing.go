package utils

import (
	"crypto/sha256"
	"crypto/subtle"

	"EverythingSuckz/fsb/config"
	"EverythingSuckz/fsb/internal/types"
)

func PackFile(messageID int, fileName string, fileSize int64, mimeType string, fileID int64) string {
	return (&types.HashableFileStruct{
		MessageID: messageID,
		FileName:  fileName,
		FileSize:  fileSize,
		MimeType:  mimeType,
		FileID:    fileID,
	}).Pack(hashKey())
}

func hashKey() []byte {
	if config.ValueOf.HashSecret != "" {
		return []byte(config.ValueOf.HashSecret)
	}
	sum := sha256.Sum256([]byte(config.ValueOf.BotToken + ":" + config.ValueOf.ApiHash))
	return sum[:]
}

func GetShortHash(fullHash string) string {
	if len(fullHash) < config.ValueOf.HashLength {
		return fullHash
	}
	return fullHash[:config.ValueOf.HashLength]
}

func IsValidHash(hash string) bool {
	if len(hash) != config.ValueOf.HashLength {
		return false
	}
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func CheckHash(inputHash string, expectedHash string) bool {
	expected := GetShortHash(expectedHash)
	if len(inputHash) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(inputHash), []byte(expected)) == 1
}
