package access

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Role controls which admin actions a Telegram user can do.
type Role string

const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
	RoleOwner Role = "owner"
)

var (
	ErrInvalidRole   = errors.New("invalid role")
	ErrUserBlocked   = errors.New("user is blocked")
	ErrUserNotFound  = errors.New("user not found")
	ErrQuotaExceeded = errors.New("quota exceeded")
	ErrInvalidUsage  = errors.New("usage values cannot be negative")
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool {
	return r == RoleUser || r == RoleAdmin || r == RoleOwner
}

// ParseRole converts a stored role string into a Role.
func ParseRole(value string) (Role, error) {
	role := Role(strings.ToLower(strings.TrimSpace(value)))
	if !role.Valid() {
		return "", fmt.Errorf("%w: %q", ErrInvalidRole, value)
	}
	return role, nil
}

// IsAdmin reports whether the role can view and manage the admin area.
func (r Role) IsAdmin() bool {
	return r == RoleAdmin || r == RoleOwner
}

// CanViewAdmin reports whether the role can open the dashboard and API.
func (r Role) CanViewAdmin() bool {
	return r.IsAdmin()
}

// CanManageLinks reports whether the role can list and revoke links.
func (r Role) CanManageLinks() bool {
	return r.IsAdmin()
}

// CanManageUsers reports whether the role can change users, roles, and quotas.
func (r Role) CanManageUsers() bool {
	return r == RoleOwner
}

// CanBroadcast reports whether the role can send a broadcast.
func (r Role) CanBroadcast() bool {
	return r == RoleOwner
}

// User is the access record for a Telegram user.
type User struct {
	TelegramID     int64
	Username       string
	Role           Role
	Blocked        bool
	DailyLinkLimit int64
	DailyByteLimit int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Limits contains daily limits. Zero means unlimited.
type Limits struct {
	DailyLinks int64
	DailyBytes int64
}

// Usage contains daily usage counters.
type Usage struct {
	LinksCreated int64
	BytesServed  int64
}

// CheckQuota checks whether adding usage stays within the limits.
func CheckQuota(limits Limits, usage Usage, linksToAdd, bytesToAdd int64) error {
	if linksToAdd < 0 || bytesToAdd < 0 {
		return ErrInvalidUsage
	}
	if limits.DailyLinks > 0 && usage.LinksCreated+linksToAdd > limits.DailyLinks {
		return fmt.Errorf("%w: daily link limit", ErrQuotaExceeded)
	}
	if limits.DailyBytes > 0 && usage.BytesServed+bytesToAdd > limits.DailyBytes {
		return fmt.Errorf("%w: daily byte limit", ErrQuotaExceeded)
	}
	return nil
}

// UserUpdate changes a user record. A nil field keeps the current value.
type UserUpdate struct {
	Role           *Role
	Blocked        *bool
	DailyLinkLimit *int64
	DailyByteLimit *int64
	Username       *string
}

// Repository is the storage boundary for users and usage.
type Repository interface {
	GetUser(ctx context.Context, telegramID int64) (*User, error)
	CreateUser(ctx context.Context, user *User) error
	UpdateUser(ctx context.Context, telegramID int64, update UserUpdate) error
	Usage(ctx context.Context, telegramID int64, day time.Time) (Usage, error)
	AddUsage(ctx context.Context, telegramID int64, day time.Time, linksToAdd, bytesToAdd int64) error
	ListUsers(ctx context.Context, limit, offset int) ([]User, int, error)
	AllUserIDs(ctx context.Context) ([]int64, error)
}

// Service is the use-case boundary for access checks.
type Service interface {
	Authorize(ctx context.Context, telegramID int64) (*User, error)
	CheckQuota(ctx context.Context, telegramID int64, day time.Time, linksToAdd, bytesToAdd int64) error
	IsAdmin(ctx context.Context, telegramID int64) (bool, error)
}
