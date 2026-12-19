package types

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"

	"github.com/gotd/td/tg"
)

type File struct {
	Location tg.InputFileLocationClass
	FileSize int64
	FileName string
	MimeType string
	ID       int64
	IsPhoto  bool
	Date     time.Time
}

type HashableFileStruct struct {
	MessageID int
	FileName  string
	FileSize  int64
	MimeType  string
	FileID    int64
}

func (f *HashableFileStruct) Pack(key []byte) string {
	hasher := hmac.New(sha256.New, key)

	writeString := func(value string) {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(value)))
		hasher.Write(length[:])
		hasher.Write([]byte(value))
	}
	writeInt64 := func(value int64) {
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(value))
		hasher.Write(buf[:])
	}

	writeInt64(int64(f.MessageID))
	writeString(f.FileName)
	writeInt64(f.FileSize)
	writeString(f.MimeType)
	writeInt64(f.FileID)

	return hex.EncodeToString(hasher.Sum(nil))
}
