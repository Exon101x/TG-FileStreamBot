package links

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/auth"
)

// ErrQuotaExceeded is returned when creating a link would pass the daily limit.
var ErrQuotaExceeded = errors.New("quota exceeded")

// Manager implements link creation, access checks, and link control.
type Manager struct {
	repo       Repository
	access     *access.Manager
	log        Logger
	defaultTTL time.Duration
	now        func() time.Time
}

// Logger is the small logging surface used by the manager.
type Logger interface {
	Error(msg string, fields ...any)
}

// NewManager creates a link manager.
func NewManager(repo Repository, accessManager *access.Manager, defaultTTL time.Duration) *Manager {
	return &Manager{
		repo:       repo,
		access:     accessManager,
		defaultTTL: defaultTTL,
		now:        func() time.Time { return time.Now().UTC() },
	}
}

// SetClock replaces the time source. Use it in tests.
func (m *Manager) SetClock(now func() time.Time) {
	if now != nil {
		m.now = now
	}
}

func newLinkToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("links: generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// Create creates a new link and returns the full token once. Only the token
// hash is stored.
func (m *Manager) Create(ctx context.Context, req CreateRequest) (*Link, string, error) {
	if req.MessageID <= 0 {
		return nil, "", errors.New("links: message ID must be positive")
	}
	if req.MaxDownloads < 0 {
		return nil, "", errors.New("links: max downloads cannot be negative")
	}
	now := m.now()
	var user *access.User
	if m.access != nil && req.OwnerID > 0 {
		var err error
		user, err = m.access.Authorize(ctx, req.OwnerID)
		if err != nil {
			return nil, "", err
		}
	}
	if req.ExpiresAt == nil && m.defaultTTL > 0 {
		expires := now.Add(m.defaultTTL)
		req.ExpiresAt = &expires
	}
	token, err := newLinkToken()
	if err != nil {
		return nil, "", err
	}
	link := &Link{
		TokenHash:    auth.HashToken(token),
		MessageID:    req.MessageID,
		OwnerID:      req.OwnerID,
		FileID:       req.FileID,
		FileName:     req.FileName,
		MimeType:     req.MimeType,
		FileSize:     req.FileSize,
		PinHash:      req.PinHash,
		ExpiresAt:    req.ExpiresAt,
		MaxDownloads: req.MaxDownloads,
		CreatedAt:    now,
	}
	var dailyLinkLimit int64
	if user != nil {
		dailyLinkLimit = user.DailyLinkLimit
	}
	if err := m.repo.CreateWithQuota(ctx, link, now, dailyLinkLimit); err != nil {
		return nil, "", err
	}
	if link.ID == 0 {
		return nil, "", errors.New("links: storage did not return an ID")
	}
	return link, token, nil
}

// Resolve validates a token and message ID. It does not check the download
// limit, so an existing download session can finish range requests.
func (m *Manager) Resolve(ctx context.Context, messageID int, token string) (*Link, error) {
	if messageID <= 0 || token == "" {
		return nil, ErrInvalidToken
	}
	link, err := m.repo.GetByTokenHash(ctx, auth.HashToken(token))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if link.MessageID != messageID {
		return nil, ErrInvalidToken
	}
	if m.access != nil && link.OwnerID > 0 {
		if _, err := m.access.Authorize(ctx, link.OwnerID); err != nil {
			return nil, err
		}
	}
	now := m.now()
	if link.IsRevoked() {
		return nil, ErrRevoked
	}
	if link.IsExpired(now) {
		return nil, ErrExpired
	}
	return link, nil
}

// CheckAccess checks whether the PIN is valid for a link.
func (m *Manager) CheckPIN(link *Link, pin string) bool {
	if link == nil || link.PinHash == "" {
		return true
	}
	return auth.VerifyPIN(pin, link.PinHash)
}

// StartDownload creates a download session if the signed cookie is new. A new
// session counts as one download. Range requests on the same session do not.
func (m *Manager) StartDownload(ctx context.Context, link *Link, sessionHash string) (bool, error) {
	if link == nil || sessionHash == "" {
		return false, errors.New("links: missing download session")
	}
	now := m.now()
	created, err := m.repo.StartSession(ctx, link.ID, sessionHash, now, now.Add(24*time.Hour))
	if err != nil {
		return false, err
	}
	return created, nil
}

// RecordServed records bytes actually sent and updates the owner usage row.
func (m *Manager) RecordServed(ctx context.Context, link *Link, sessionHash string, bytes int64) error {
	if link == nil || bytes <= 0 {
		return nil
	}
	return m.repo.AddServed(ctx, link.ID, link.OwnerID, sessionHash, bytes, m.now())
}

// Revoke marks a link revoked.
func (m *Manager) Revoke(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrNotFound
	}
	return m.repo.Revoke(ctx, id, m.now())
}

// UpdatePolicy changes link expiry and download limit.
func (m *Manager) UpdatePolicy(ctx context.Context, id int64, update PolicyUpdate) error {
	if id <= 0 {
		return ErrNotFound
	}
	if update.MaxDownloads != nil && *update.MaxDownloads < 0 {
		return errors.New("links: max downloads cannot be negative")
	}
	return m.repo.UpdatePolicy(ctx, id, update)
}

// List returns links that match the filter.
func (m *Manager) List(ctx context.Context, filter ListFilter) ([]Link, error) {
	return m.repo.List(ctx, filter)
}

// GetByID returns one link.
func (m *Manager) GetByID(ctx context.Context, id int64) (*Link, error) {
	return m.repo.GetByID(ctx, id)
}

// Access returns the access manager. It may be nil in low-level tests.
func (m *Manager) Access() *access.Manager {
	return m.access
}
