package links

import (
	"context"
	"errors"
	"time"
)

// Status describes the current access state of a link.
type Status string

const (
	StatusActive    Status = "active"
	StatusExpired   Status = "expired"
	StatusRevoked   Status = "revoked"
	StatusExhausted Status = "exhausted"
)

var (
	ErrNotFound     = errors.New("link not found")
	ErrInvalidToken = errors.New("invalid link token")
	ErrExpired      = errors.New("link expired")
	ErrRevoked      = errors.New("link revoked")
	ErrExhausted    = errors.New("link download limit reached")
	ErrPinRequired  = errors.New("link pin required")
	ErrInvalidPin   = errors.New("invalid link pin")
)

// Link is the stored link record and its access policy.
type Link struct {
	ID            int64
	TokenHash     string
	MessageID     int
	OwnerID       int64
	FileID        int64
	FileName      string
	MimeType      string
	FileSize      int64
	PinHash       string
	ExpiresAt     *time.Time
	MaxDownloads  int64
	DownloadCount int64
	BytesServed   int64
	RevokedAt     *time.Time
	CreatedAt     time.Time
	LastAccessAt  *time.Time
}

// IsRevoked reports whether an admin revoked the link.
func (l *Link) IsRevoked() bool {
	return l != nil && l.RevokedAt != nil
}

// IsExpired reports whether the link has reached its expiry time.
func (l *Link) IsExpired(now time.Time) bool {
	return l != nil && l.ExpiresAt != nil && !now.Before(*l.ExpiresAt)
}

// IsExhausted reports whether the link reached its download limit.
func (l *Link) IsExhausted() bool {
	return l != nil && l.MaxDownloads > 0 && l.DownloadCount >= l.MaxDownloads
}

// Status returns the first blocking state. Revoked links stay revoked even
// after their expiry time or download limit pass.
func (l *Link) IsOneTime() bool {
	return l != nil && l.MaxDownloads == 1
}

func (l *Link) Status(now time.Time) Status {
	if l == nil || l.IsRevoked() {
		return StatusRevoked
	}
	if l.IsExpired(now) {
		return StatusExpired
	}
	if l.IsExhausted() {
		return StatusExhausted
	}
	return StatusActive
}

// CreateRequest contains the values needed to issue a new link.
type CreateRequest struct {
	MessageID    int
	OwnerID      int64
	FileID       int64
	FileName     string
	MimeType     string
	FileSize     int64
	PinHash      string
	ExpiresAt    *time.Time
	MaxDownloads int64
}

// PolicyUpdate changes link policy fields. A nil field keeps the current value.
type PolicyUpdate struct {
	ExpiresAt      *time.Time
	ClearExpiresAt bool
	MaxDownloads   *int64
}

// ListFilter limits link list queries.
type ListFilter struct {
	OwnerID int64
	Cursor  int64
	Limit   int
	Status  Status
	Search  string
}

// Repository is the storage boundary for links.
type Repository interface {
	Create(ctx context.Context, link *Link) error
	CreateWithQuota(ctx context.Context, link *Link, day time.Time, dailyLinkLimit int64) error
	GetByTokenHash(ctx context.Context, tokenHash string) (*Link, error)
	GetByID(ctx context.Context, id int64) (*Link, error)
	List(ctx context.Context, filter ListFilter) ([]Link, error)
	Revoke(ctx context.Context, id int64, at time.Time) error
	UpdatePolicy(ctx context.Context, id int64, update PolicyUpdate) error
	StartSession(ctx context.Context, linkID int64, sessionHash string, now, expiresAt time.Time) (bool, error)
	AddServed(ctx context.Context, linkID, ownerID int64, sessionHash string, bytes int64, now time.Time) error
	CleanupSessions(ctx context.Context, now time.Time) error
}

// Service is the use-case boundary for creating and controlling links.
type Service interface {
	Create(ctx context.Context, req CreateRequest) (link *Link, token string, err error)
	Resolve(ctx context.Context, messageID int, token string) (*Link, error)
	Revoke(ctx context.Context, id int64) error
	UpdatePolicy(ctx context.Context, id int64, update PolicyUpdate) error
	List(ctx context.Context, filter ListFilter) ([]Link, error)
}
