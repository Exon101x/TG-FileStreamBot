package access

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Manager implements user roles, blocking, and quota checks.
type Manager struct {
	repo     Repository
	ownerIDs map[int64]bool
	adminIDs map[int64]bool
	limits   Limits
	adminOn  bool
	now      func() time.Time
}

// NewManager creates an access manager.
func NewManager(repo Repository, ownerIDs, adminIDs []int64, defaults Limits, adminEnabled bool) *Manager {
	m := &Manager{
		repo:     repo,
		ownerIDs: make(map[int64]bool, len(ownerIDs)),
		adminIDs: make(map[int64]bool, len(adminIDs)),
		limits:   defaults,
		adminOn:  adminEnabled,
		now:      func() time.Time { return time.Now().UTC() },
	}
	for _, id := range ownerIDs {
		if id > 0 {
			m.ownerIDs[id] = true
		}
	}
	for _, id := range adminIDs {
		if id > 0 {
			m.adminIDs[id] = true
		}
	}
	return m
}

// SetClock replaces the time source. Use it in tests.
func (m *Manager) SetClock(now func() time.Time) {
	if now != nil {
		m.now = now
	}
}

// AdminAvailable reports whether admin features are enabled and an owner exists.
func (m *Manager) AdminAvailable() bool {
	return m.adminOn && len(m.ownerIDs) > 0
}

// Day converts a time into its UTC day start.
func Day(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func (m *Manager) roleFor(id int64, stored Role) Role {
	if m.ownerIDs[id] {
		return RoleOwner
	}
	if m.adminIDs[id] {
		if stored == RoleOwner {
			return RoleOwner
		}
		return RoleAdmin
	}
	if stored.Valid() {
		return stored
	}
	return RoleUser
}

// Authorize returns the user record, creating it with configured defaults when
// it is missing, and rejects blocked users.
func (m *Manager) Authorize(ctx context.Context, telegramID int64) (*User, error) {
	if telegramID <= 0 {
		return nil, ErrUserNotFound
	}
	user, err := m.repo.GetUser(ctx, telegramID)
	if err != nil {
		if !errors.Is(err, ErrUserNotFound) {
			return nil, err
		}
		now := m.now()
		user = &User{
			TelegramID:     telegramID,
			Role:           m.roleFor(telegramID, RoleUser),
			DailyLinkLimit: m.limits.DailyLinks,
			DailyByteLimit: m.limits.DailyBytes,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := m.repo.CreateUser(ctx, user); err != nil && !errors.Is(err, ErrUserNotFound) {
			return nil, err
		}
		// Reload in case another goroutine created the row first.
		if reloaded, getErr := m.repo.GetUser(ctx, telegramID); getErr == nil {
			user = reloaded
		}
	} else {
		wantRole := m.roleFor(telegramID, user.Role)
		if wantRole != user.Role {
			if err := m.repo.UpdateUser(ctx, telegramID, UserUpdate{Role: &wantRole}); err != nil {
				return nil, err
			}
			user.Role = wantRole
		}
	}
	if user.Blocked {
		return nil, ErrUserBlocked
	}
	return user, nil
}

// SyncUser stores the current Telegram username and returns the user.
func (m *Manager) SyncUser(ctx context.Context, telegramID int64, username string) (*User, error) {
	user, err := m.Authorize(ctx, telegramID)
	if err != nil {
		return nil, err
	}
	if username != "" && username != user.Username {
		if err := m.repo.UpdateUser(ctx, telegramID, UserUpdate{Username: &username}); err != nil {
			return nil, err
		}
		user.Username = username
	}
	return user, nil
}

// CheckQuota checks daily limits for a user.
func (m *Manager) CheckQuota(ctx context.Context, telegramID int64, day time.Time, linksToAdd, bytesToAdd int64) error {
	user, err := m.Authorize(ctx, telegramID)
	if err != nil {
		return err
	}
	usage, err := m.repo.Usage(ctx, telegramID, Day(day))
	if err != nil {
		return err
	}
	limits := Limits{DailyLinks: user.DailyLinkLimit, DailyBytes: user.DailyByteLimit}
	return CheckQuota(limits, usage, linksToAdd, bytesToAdd)
}

// AddUsage adds usage counters for a user and UTC day. Bytes may be negative to
// adjust a reservation.
func (m *Manager) AddUsage(ctx context.Context, telegramID int64, day time.Time, linksToAdd, bytesToAdd int64) error {
	if telegramID <= 0 {
		return nil
	}
	if linksToAdd < 0 {
		return ErrInvalidUsage
	}
	return m.repo.AddUsage(ctx, telegramID, Day(day), linksToAdd, bytesToAdd)
}

// Usage returns current usage for a user and UTC day.
func (m *Manager) Usage(ctx context.Context, telegramID int64, day time.Time) (Usage, error) {
	return m.repo.Usage(ctx, telegramID, Day(day))
}

// IsAdmin reports whether a user has admin or owner role.
func (m *Manager) IsAdmin(ctx context.Context, telegramID int64) (bool, error) {
	user, err := m.Authorize(ctx, telegramID)
	if err != nil {
		if errors.Is(err, ErrUserBlocked) || errors.Is(err, ErrUserNotFound) {
			return false, nil
		}
		return false, err
	}
	return user.Role.IsAdmin(), nil
}

// User returns the user record without creating it.
func (m *Manager) User(ctx context.Context, telegramID int64) (*User, error) {
	return m.repo.GetUser(ctx, telegramID)
}

// ListUsers returns users and the total count.
func (m *Manager) ListUsers(ctx context.Context, limit, offset int) ([]User, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	return m.repo.ListUsers(ctx, limit, offset)
}

// AllUserIDs returns all known user IDs for broadcast.
func (m *Manager) AllUserIDs(ctx context.Context) ([]int64, error) {
	return m.repo.AllUserIDs(ctx)
}

// UpdateUser validates and stores changes to a user.
func (m *Manager) UpdateUser(ctx context.Context, telegramID int64, update UserUpdate) (*User, error) {
	if telegramID <= 0 {
		return nil, ErrUserNotFound
	}
	if _, err := m.repo.GetUser(ctx, telegramID); err != nil {
		return nil, err
	}
	if update.Role != nil && !update.Role.Valid() {
		return nil, fmt.Errorf("%w: %q", ErrInvalidRole, *update.Role)
	}
	if update.DailyLinkLimit != nil && *update.DailyLinkLimit < 0 {
		return nil, errors.New("daily link limit cannot be negative")
	}
	if update.DailyByteLimit != nil && *update.DailyByteLimit < 0 {
		return nil, errors.New("daily byte limit cannot be negative")
	}
	if err := m.repo.UpdateUser(ctx, telegramID, update); err != nil {
		return nil, err
	}
	return m.repo.GetUser(ctx, telegramID)
}

// ConfiguredRole returns the role from OWNER_IDS or ADMIN_IDS, if present.
func (m *Manager) ConfiguredRole(telegramID int64) (Role, bool) {
	if m.ownerIDs[telegramID] {
		return RoleOwner, true
	}
	if m.adminIDs[telegramID] {
		return RoleAdmin, true
	}
	return "", false
}
