package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"EverythingSuckz/fsb/internal/access"
)

// UsersRepo is the SQLite implementation of access.Repository.
type UsersRepo struct {
	store *Store
}

func NewUsersRepo(s *Store) *UsersRepo { return &UsersRepo{store: s} }

func scanUser(scanner interface{ Scan(...any) error }) (*access.User, error) {
	var u access.User
	var role string
	var blocked int
	var createdAt, updatedAt int64
	err := scanner.Scan(
		&u.TelegramID, &u.Username, &role, &blocked,
		&u.DailyLinkLimit, &u.DailyByteLimit, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	parsed, err := access.ParseRole(role)
	if err != nil {
		return nil, err
	}
	u.Role = parsed
	u.Blocked = blocked != 0
	u.CreatedAt = time.Unix(createdAt, 0).UTC()
	u.UpdatedAt = time.Unix(updatedAt, 0).UTC()
	return &u, nil
}

const userColumns = `telegram_id, username, role, blocked, daily_link_limit, daily_byte_limit, created_at, updated_at`

func (r *UsersRepo) GetUser(ctx context.Context, telegramID int64) (*access.User, error) {
	row := r.store.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE telegram_id = ?`, telegramID)
	user, err := scanUser(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, access.ErrUserNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get user: %w", err)
	}
	return user, nil
}

func (r *UsersRepo) CreateUser(ctx context.Context, user *access.User) error {
	if user == nil {
		return errors.New("store: nil user")
	}
	now := time.Now().UTC()
	if user.CreatedAt.IsZero() {
		user.CreatedAt = now
	}
	if user.UpdatedAt.IsZero() {
		user.UpdatedAt = now
	}
	_, err := r.store.db.ExecContext(ctx, `
		INSERT INTO users (telegram_id, username, role, blocked, daily_link_limit, daily_byte_limit, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(telegram_id) DO NOTHING`,
		user.TelegramID, user.Username, string(user.Role), boolInt(user.Blocked),
		user.DailyLinkLimit, user.DailyByteLimit, user.CreatedAt.UTC().Unix(), user.UpdatedAt.UTC().Unix(),
	)
	if err != nil {
		return fmt.Errorf("store: create user: %w", err)
	}
	return nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (r *UsersRepo) UpdateUser(ctx context.Context, telegramID int64, update access.UserUpdate) error {
	return r.store.WithTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE telegram_id = ?`, telegramID)
		user, err := scanUser(row)
		if errors.Is(err, sql.ErrNoRows) {
			return access.ErrUserNotFound
		}
		if err != nil {
			return fmt.Errorf("store: get user: %w", err)
		}
		if update.Role != nil {
			user.Role = *update.Role
		}
		if update.Blocked != nil {
			user.Blocked = *update.Blocked
		}
		if update.DailyLinkLimit != nil {
			user.DailyLinkLimit = *update.DailyLinkLimit
		}
		if update.DailyByteLimit != nil {
			user.DailyByteLimit = *update.DailyByteLimit
		}
		if update.Username != nil {
			user.Username = *update.Username
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE users SET username = ?, role = ?, blocked = ?,
				daily_link_limit = ?, daily_byte_limit = ?, updated_at = ?
			WHERE telegram_id = ?`,
			user.Username, string(user.Role), boolInt(user.Blocked),
			user.DailyLinkLimit, user.DailyByteLimit, time.Now().UTC().Unix(), telegramID,
		)
		if err != nil {
			return fmt.Errorf("store: update user: %w", err)
		}
		return nil
	})
}

func (r *UsersRepo) Usage(ctx context.Context, telegramID int64, day time.Time) (access.Usage, error) {
	var usage access.Usage
	err := r.store.db.QueryRowContext(ctx,
		`SELECT links_created, bytes_served FROM usage_daily WHERE user_id = ? AND day = ?`,
		telegramID, dayString(day),
	).Scan(&usage.LinksCreated, &usage.BytesServed)
	if errors.Is(err, sql.ErrNoRows) {
		return usage, nil
	}
	if err != nil {
		return usage, fmt.Errorf("store: get usage: %w", err)
	}
	return usage, nil
}

func (r *UsersRepo) AddUsage(ctx context.Context, telegramID int64, day time.Time, linksToAdd, bytesToAdd int64) error {
	return r.store.WithTx(ctx, func(tx *sql.Tx) error {
		var currentLinks, currentBytes int64
		err := tx.QueryRowContext(ctx,
			`SELECT links_created, bytes_served FROM usage_daily WHERE user_id = ? AND day = ?`,
			telegramID, dayString(day),
		).Scan(&currentLinks, &currentBytes)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: read usage: %w", err)
		}
		currentLinks += linksToAdd
		if currentLinks < 0 {
			currentLinks = 0
		}
		currentBytes += bytesToAdd
		if currentBytes < 0 {
			currentBytes = 0
		}
		_, err = tx.ExecContext(ctx, `
			INSERT INTO usage_daily (user_id, day, links_created, bytes_served)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(user_id, day) DO UPDATE SET
				links_created = excluded.links_created,
				bytes_served = excluded.bytes_served`,
			telegramID, dayString(day), currentLinks, currentBytes,
		)
		if err != nil {
			return fmt.Errorf("store: save usage: %w", err)
		}
		return nil
	})
}

func (r *UsersRepo) ListUsers(ctx context.Context, limit, offset int) ([]access.User, int, error) {
	var total int
	if err := r.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("store: count users: %w", err)
	}
	rows, err := r.store.db.QueryContext(ctx,
		`SELECT `+userColumns+` FROM users ORDER BY created_at DESC, telegram_id DESC LIMIT ? OFFSET ?`,
		limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("store: list users: %w", err)
	}
	defer rows.Close()
	users := make([]access.User, 0, limit)
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("store: scan user: %w", err)
		}
		users = append(users, *user)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: iterate users: %w", err)
	}
	return users, total, nil
}

func (r *UsersRepo) AllUserIDs(ctx context.Context) ([]int64, error) {
	rows, err := r.store.db.QueryContext(ctx, `SELECT telegram_id FROM users ORDER BY telegram_id`)
	if err != nil {
		return nil, fmt.Errorf("store: list user IDs: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan user ID: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
