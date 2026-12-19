package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"EverythingSuckz/fsb/internal/access"
	"EverythingSuckz/fsb/internal/admin"
)

// AdminRepo is the SQLite implementation of admin.Repository.
type AdminRepo struct {
	store *Store
}

func NewAdminRepo(s *Store) *AdminRepo { return &AdminRepo{store: s} }

func (r *AdminRepo) CreateLoginCode(ctx context.Context, code *admin.LoginCode) error {
	if code == nil {
		return errors.New("store: nil login code")
	}
	if code.CreatedAt.IsZero() {
		code.CreatedAt = time.Now().UTC()
	}
	_, err := r.store.db.ExecContext(ctx, `
		INSERT INTO admin_login_codes (code_hash, user_id, role, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		code.CodeHash, code.UserID, string(code.Role), code.ExpiresAt.UTC().Unix(), code.CreatedAt.UTC().Unix())
	if err != nil {
		return fmt.Errorf("store: create login code: %w", err)
	}
	return nil
}

func (r *AdminRepo) ConsumeLoginCode(ctx context.Context, codeHash string, now time.Time) (*admin.LoginCode, error) {
	var code admin.LoginCode
	err := r.store.WithTx(ctx, func(tx *sql.Tx) error {
		var role string
		var expiresAt, createdAt int64
		var usedAt sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			SELECT code_hash, user_id, role, expires_at, used_at, created_at
			FROM admin_login_codes WHERE code_hash = ?`, codeHash,
		).Scan(&code.CodeHash, &code.UserID, &role, &expiresAt, &usedAt, &createdAt)
		if errors.Is(err, sql.ErrNoRows) {
			return admin.ErrInvalidCode
		}
		if err != nil {
			return fmt.Errorf("store: read login code: %w", err)
		}
		if usedAt.Valid || expiresAt <= now.UTC().Unix() {
			return admin.ErrInvalidCode
		}
		parsed, err := access.ParseRole(role)
		if err != nil {
			return err
		}
		code.Role = parsed
		code.ExpiresAt = time.Unix(expiresAt, 0).UTC()
		code.CreatedAt = time.Unix(createdAt, 0).UTC()
		if _, err := tx.ExecContext(ctx,
			`UPDATE admin_login_codes SET used_at = ? WHERE code_hash = ? AND used_at IS NULL`,
			now.UTC().Unix(), codeHash); err != nil {
			return fmt.Errorf("store: mark login code used: %w", err)
		}
		used := now.UTC()
		code.UsedAt = &used
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &code, nil
}

func (r *AdminRepo) CreateSession(ctx context.Context, session *admin.Session) error {
	if session == nil {
		return errors.New("store: nil admin session")
	}
	if session.CreatedAt.IsZero() {
		session.CreatedAt = time.Now().UTC()
	}
	_, err := r.store.db.ExecContext(ctx, `
		INSERT INTO admin_sessions (session_hash, user_id, csrf_token, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?)`,
		session.SessionHash, session.UserID, session.CSRFToken,
		session.CreatedAt.UTC().Unix(), session.ExpiresAt.UTC().Unix())
	if err != nil {
		return fmt.Errorf("store: create admin session: %w", err)
	}
	return nil
}

func (r *AdminRepo) GetSession(ctx context.Context, sessionHash string, now time.Time) (*admin.Session, error) {
	var s admin.Session
	var createdAt, expiresAt int64
	err := r.store.db.QueryRowContext(ctx, `
		SELECT session_hash, user_id, csrf_token, created_at, expires_at
		FROM admin_sessions WHERE session_hash = ? AND expires_at > ?`,
		sessionHash, now.UTC().Unix(),
	).Scan(&s.SessionHash, &s.UserID, &s.CSRFToken, &createdAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, admin.ErrUnauthorized
	}
	if err != nil {
		return nil, fmt.Errorf("store: get admin session: %w", err)
	}
	s.CreatedAt = time.Unix(createdAt, 0).UTC()
	s.ExpiresAt = time.Unix(expiresAt, 0).UTC()
	return &s, nil
}

func (r *AdminRepo) DeleteSession(ctx context.Context, sessionHash string) error {
	_, err := r.store.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE session_hash = ?`, sessionHash)
	if err != nil {
		return fmt.Errorf("store: delete admin session: %w", err)
	}
	return nil
}

func (r *AdminRepo) Overview(ctx context.Context, day time.Time) (admin.Overview, error) {
	var o admin.Overview
	now := time.Now().UTC().Unix()
	if err := r.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM links`).Scan(&o.Links); err != nil {
		return o, fmt.Errorf("store: count links: %w", err)
	}
	if err := r.store.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM links
		WHERE revoked_at IS NULL
		  AND (expires_at IS NULL OR expires_at > ?)
		  AND (max_downloads = 0 OR download_count < max_downloads)`, now).Scan(&o.ActiveLinks); err != nil {
		return o, fmt.Errorf("store: count active links: %w", err)
	}
	if err := r.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&o.Users); err != nil {
		return o, fmt.Errorf("store: count users: %w", err)
	}
	if err := r.store.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(bytes_served), 0) FROM links`).Scan(&o.BytesServed); err != nil {
		return o, fmt.Errorf("store: sum bytes: %w", err)
	}
	if err := r.store.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(bytes_served), 0) FROM usage_daily WHERE day = ?`,
		dayString(day)).Scan(&o.BytesToday); err != nil {
		return o, fmt.Errorf("store: sum today bytes: %w", err)
	}
	return o, nil
}

// CleanupAuth removes expired login codes and admin sessions.
func (r *AdminRepo) CleanupAuth(ctx context.Context, now time.Time) error {
	if _, err := r.store.db.ExecContext(ctx,
		`DELETE FROM admin_login_codes WHERE expires_at <= ? OR used_at IS NOT NULL`,
		now.UTC().Unix()); err != nil {
		return err
	}
	_, err := r.store.db.ExecContext(ctx, `DELETE FROM admin_sessions WHERE expires_at <= ?`, now.UTC().Unix())
	return err
}
