package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"EverythingSuckz/fsb/internal/links"
)

// LinksRepo is the SQLite implementation of links.Repository.
type LinksRepo struct {
	store *Store
}

func NewLinksRepo(s *Store) *LinksRepo { return &LinksRepo{store: s} }

func unixOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Unix()
}

func timePtr(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0).UTC()
	return &t
}

func dayString(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

func (r *LinksRepo) Create(ctx context.Context, link *links.Link) error {
	return r.create(ctx, link, time.Time{}, 0, false)
}

func (r *LinksRepo) CreateWithQuota(ctx context.Context, link *links.Link, day time.Time, dailyLinkLimit int64) error {
	return r.create(ctx, link, day, dailyLinkLimit, true)
}

func (r *LinksRepo) create(ctx context.Context, link *links.Link, day time.Time, dailyLinkLimit int64, withUsage bool) error {
	if link == nil {
		return errors.New("store: nil link")
	}
	if link.CreatedAt.IsZero() {
		link.CreatedAt = time.Now().UTC()
	}
	return r.store.WithTx(ctx, func(tx *sql.Tx) error {
		if withUsage && link.OwnerID > 0 {
			if dailyLinkLimit > 0 {
				var used int64
				err := tx.QueryRowContext(ctx,
					`SELECT links_created FROM usage_daily WHERE user_id = ? AND day = ?`,
					link.OwnerID, dayString(day),
				).Scan(&used)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("store: read link usage: %w", err)
				}
				if used+1 > dailyLinkLimit {
					return links.ErrQuotaExceeded
				}
			}
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO links (
				token_hash, message_id, owner_id, file_id, file_name, mime_type,
				file_size, pin_hash, expires_at, max_downloads, download_count,
				bytes_served, revoked_at, created_at, last_access_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			link.TokenHash, link.MessageID, link.OwnerID, link.FileID, link.FileName, link.MimeType,
			link.FileSize, link.PinHash, unixOrNil(link.ExpiresAt), link.MaxDownloads, link.DownloadCount,
			link.BytesServed, unixOrNil(link.RevokedAt), link.CreatedAt.UTC().Unix(), unixOrNil(link.LastAccessAt),
		)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return links.ErrInvalidToken
			}
			return fmt.Errorf("store: create link: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("store: create link id: %w", err)
		}
		link.ID = id
		if withUsage && link.OwnerID > 0 {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO usage_daily (user_id, day, links_created, bytes_served)
				VALUES (?, ?, 1, 0)
				ON CONFLICT(user_id, day) DO UPDATE SET links_created = links_created + 1`,
				link.OwnerID, dayString(day),
			); err != nil {
				return fmt.Errorf("store: add link usage: %w", err)
			}
		}
		return nil
	})
}

func scanLink(scanner interface{ Scan(...any) error }) (*links.Link, error) {
	var l links.Link
	var expiresAt, revokedAt, lastAccessAt sql.NullInt64
	var createdAt int64
	err := scanner.Scan(
		&l.ID, &l.TokenHash, &l.MessageID, &l.OwnerID, &l.FileID, &l.FileName, &l.MimeType,
		&l.FileSize, &l.PinHash, &expiresAt, &l.MaxDownloads, &l.DownloadCount,
		&l.BytesServed, &revokedAt, &createdAt, &lastAccessAt,
	)
	if err != nil {
		return nil, err
	}
	l.ExpiresAt = timePtr(expiresAt)
	l.RevokedAt = timePtr(revokedAt)
	l.LastAccessAt = timePtr(lastAccessAt)
	l.CreatedAt = time.Unix(createdAt, 0).UTC()
	return &l, nil
}

const linkColumns = `id, token_hash, message_id, owner_id, file_id, file_name, mime_type,
	file_size, pin_hash, expires_at, max_downloads, download_count, bytes_served,
	revoked_at, created_at, last_access_at`

func (r *LinksRepo) GetByTokenHash(ctx context.Context, tokenHash string) (*links.Link, error) {
	row := r.store.db.QueryRowContext(ctx, `SELECT `+linkColumns+` FROM links WHERE token_hash = ?`, tokenHash)
	link, err := scanLink(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, links.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get link by token: %w", err)
	}
	return link, nil
}

func (r *LinksRepo) GetByID(ctx context.Context, id int64) (*links.Link, error) {
	row := r.store.db.QueryRowContext(ctx, `SELECT `+linkColumns+` FROM links WHERE id = ?`, id)
	link, err := scanLink(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, links.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get link: %w", err)
	}
	return link, nil
}

func (r *LinksRepo) List(ctx context.Context, filter links.ListFilter) ([]links.Link, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var where []string
	var args []any
	if filter.OwnerID > 0 {
		where = append(where, "owner_id = ?")
		args = append(args, filter.OwnerID)
	}
	if filter.Cursor > 0 {
		where = append(where, "id < ?")
		args = append(args, filter.Cursor)
	}
	if filter.Search != "" {
		where = append(where, `(file_name LIKE ? ESCAPE '\' OR CAST(message_id AS TEXT) = ?)`)
		search := "%" + escapeLike(filter.Search) + "%"
		args = append(args, search, strings.TrimSpace(filter.Search))
	}
	now := time.Now().UTC().Unix()
	switch filter.Status {
	case links.StatusRevoked:
		where = append(where, "revoked_at IS NOT NULL")
	case links.StatusExpired:
		where = append(where, "revoked_at IS NULL AND expires_at IS NOT NULL AND expires_at <= ?")
		args = append(args, now)
	case links.StatusExhausted:
		where = append(where, "revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?) AND max_downloads > 0 AND download_count >= max_downloads")
		args = append(args, now)
	case links.StatusActive:
		where = append(where, "revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?) AND (max_downloads = 0 OR download_count < max_downloads)")
		args = append(args, now)
	}
	query := `SELECT ` + linkColumns + ` FROM links`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := r.store.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list links: %w", err)
	}
	defer rows.Close()
	out := make([]links.Link, 0, limit)
	for rows.Next() {
		link, err := scanLink(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan link: %w", err)
		}
		out = append(out, *link)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate links: %w", err)
	}
	return out, nil
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func (r *LinksRepo) Revoke(ctx context.Context, id int64, at time.Time) error {
	res, err := r.store.db.ExecContext(ctx,
		`UPDATE links SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`,
		at.UTC().Unix(), id)
	if err != nil {
		return fmt.Errorf("store: revoke link: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return links.ErrNotFound
	}
	return nil
}

func (r *LinksRepo) UpdatePolicy(ctx context.Context, id int64, update links.PolicyUpdate) error {
	return r.store.WithTx(ctx, func(tx *sql.Tx) error {
		link, err := r.getTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if update.ClearExpiresAt {
			link.ExpiresAt = nil
		} else if update.ExpiresAt != nil {
			link.ExpiresAt = update.ExpiresAt
		}
		if update.MaxDownloads != nil {
			link.MaxDownloads = *update.MaxDownloads
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE links SET expires_at = ?, max_downloads = ? WHERE id = ?`,
			unixOrNil(link.ExpiresAt), link.MaxDownloads, id)
		if err != nil {
			return fmt.Errorf("store: update link policy: %w", err)
		}
		return nil
	})
}

func (r *LinksRepo) getTx(ctx context.Context, tx *sql.Tx, id int64) (*links.Link, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+linkColumns+` FROM links WHERE id = ?`, id)
	link, err := scanLink(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, links.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("store: get link: %w", err)
	}
	return link, nil
}

func (r *LinksRepo) StartSession(ctx context.Context, linkID int64, sessionHash string, now, expiresAt time.Time) (bool, error) {
	created := false
	err := r.store.WithTx(ctx, func(tx *sql.Tx) error {
		link, err := r.getTx(ctx, tx, linkID)
		if err != nil {
			return err
		}
		var exists int
		err = tx.QueryRowContext(ctx,
			`SELECT 1 FROM download_sessions WHERE link_id = ? AND session_hash = ?`,
			linkID, sessionHash).Scan(&exists)
		if err == nil {
			_, err = tx.ExecContext(ctx,
				`UPDATE download_sessions SET expires_at = MAX(expires_at, ?) WHERE link_id = ? AND session_hash = ?`,
				expiresAt.UTC().Unix(), linkID, sessionHash)
			if err != nil {
				return fmt.Errorf("store: extend download session: %w", err)
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("store: read download session: %w", err)
		}
		if link.IsRevoked() {
			return links.ErrRevoked
		}
		if link.IsExpired(now) {
			return links.ErrExpired
		}
		if link.IsExhausted() {
			return links.ErrExhausted
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO download_sessions (link_id, session_hash, bytes_served, created_at, expires_at)
			VALUES (?, ?, 0, ?, ?)`,
			linkID, sessionHash, now.UTC().Unix(), expiresAt.UTC().Unix()); err != nil {
			return fmt.Errorf("store: create download session: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE links SET download_count = download_count + 1, last_access_at = ? WHERE id = ?`,
			now.UTC().Unix(), linkID); err != nil {
			return fmt.Errorf("store: count download: %w", err)
		}
		created = true
		return nil
	})
	return created, err
}

func (r *LinksRepo) AddServed(ctx context.Context, linkID, ownerID int64, sessionHash string, bytes int64, now time.Time) error {
	if bytes <= 0 {
		return nil
	}
	return r.store.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE links SET bytes_served = bytes_served + ?, last_access_at = ? WHERE id = ?`,
			bytes, now.UTC().Unix(), linkID); err != nil {
			return fmt.Errorf("store: add link bytes: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE download_sessions SET bytes_served = bytes_served + ? WHERE link_id = ? AND session_hash = ?`,
			bytes, linkID, sessionHash); err != nil {
			return fmt.Errorf("store: add session bytes: %w", err)
		}
		// Daily byte usage is reserved and adjusted by the access service.
		return nil
	})
}

func (r *LinksRepo) CleanupSessions(ctx context.Context, now time.Time) error {
	_, err := r.store.db.ExecContext(ctx, `DELETE FROM download_sessions WHERE expires_at <= ?`, now.UTC().Unix())
	return err
}
