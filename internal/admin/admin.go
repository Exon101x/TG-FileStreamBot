package admin

import (
	"context"
	"errors"
	"time"

	"EverythingSuckz/fsb/internal/access"
)

var (
	ErrInvalidCode    = errors.New("invalid or expired login code")
	ErrUnauthorized   = errors.New("authentication required")
	ErrForbidden      = errors.New("forbidden")
	ErrCSRF           = errors.New("invalid csrf token")
	ErrAdminDisabled  = errors.New("admin features are disabled")
	ErrLoginCodeLimit = errors.New("too many login attempts")
)

// LoginCode is a one-time dashboard login code. Only its hash is stored.
type LoginCode struct {
	CodeHash  string
	UserID    int64
	Role      access.Role
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// Session is a stored dashboard session. Only the token hash is stored.
type Session struct {
	SessionHash string
	UserID      int64
	CSRFToken   string
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

// Overview contains dashboard summary values.
type Overview struct {
	Links        int64 `json:"links"`
	ActiveLinks  int64 `json:"active_links"`
	Users        int64 `json:"users"`
	BytesServed  int64 `json:"bytes_served"`
	BytesToday   int64 `json:"bytes_today"`
	ActiveStream int64 `json:"active_streams"`
}

// Repository is the storage boundary for admin auth and overview stats.
type Repository interface {
	CreateLoginCode(ctx context.Context, code *LoginCode) error
	ConsumeLoginCode(ctx context.Context, codeHash string, now time.Time) (*LoginCode, error)
	CreateSession(ctx context.Context, session *Session) error
	GetSession(ctx context.Context, sessionHash string, now time.Time) (*Session, error)
	DeleteSession(ctx context.Context, sessionHash string) error
	Overview(ctx context.Context, day time.Time) (Overview, error)
}
