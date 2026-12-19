package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "nested", "fsb.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, ctx
}

func TestOpenAppliesMigrationsAndIsIdempotent(t *testing.T) {
	s, ctx := openTestStore(t)

	version, err := s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != 2 {
		t.Fatalf("schema version = %d, want 2", version)
	}

	rows, err := s.DB().QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	tables := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table: %v", err)
		}
		tables[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close tables: %v", err)
	}
	for _, name := range []string{
		"schema_migrations", "users", "links", "download_sessions", "usage_daily", "admin_sessions", "admin_login_codes",
	} {
		if !tables[name] {
			t.Fatalf("table %q is missing", name)
		}
	}

	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	version, err = s.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion after second migrate: %v", err)
	}
	if version != 2 {
		t.Fatalf("schema version after second migrate = %d, want 2", version)
	}
}

func TestOpenReusesDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "fsb.db")

	first, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}

	second, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer second.Close()

	version, err := second.SchemaVersion(ctx)
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if version != 2 {
		t.Fatalf("schema version = %d, want 2", version)
	}
}

func TestOpenAppliesSQLiteSettings(t *testing.T) {
	s, ctx := openTestStore(t)

	var journalMode string
	if err := s.DB().QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("read journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var foreignKeys int
	if err := s.DB().QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatalf("read foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
	}

	var busyTimeout int
	if err := s.DB().QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
	}
}

func TestForeignKeysAndCascade(t *testing.T) {
	s, ctx := openTestStore(t)
	db := s.DB()

	result, err := db.ExecContext(ctx, `INSERT INTO links (token_hash, message_id) VALUES ('token-hash', 10)`)
	if err != nil {
		t.Fatalf("insert link: %v", err)
	}
	linkID, err := result.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id: %v", err)
	}

	if _, err := db.ExecContext(ctx,
		`INSERT INTO download_sessions (link_id, session_hash, expires_at) VALUES (?, 'session-1', 123)`, linkID,
	); err != nil {
		t.Fatalf("insert download session: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO download_sessions (link_id, session_hash, expires_at) VALUES (9999, 'session-2', 123)`,
	); err == nil {
		t.Fatal("insert with missing link must fail")
	}

	if _, err := db.ExecContext(ctx, `DELETE FROM links WHERE id = ?`, linkID); err != nil {
		t.Fatalf("delete link: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_sessions`).Scan(&count); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if count != 0 {
		t.Fatalf("download session count = %d, want 0 after cascade delete", count)
	}
}

func TestWithTxCommitAndRollback(t *testing.T) {
	s, ctx := openTestStore(t)

	if err := s.WithTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO users (telegram_id, username, role) VALUES (1, 'alice', 'user')`)
		return err
	}); err != nil {
		t.Fatalf("commit transaction: %v", err)
	}

	rollbackErr := errors.New("stop")
	err := s.WithTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO users (telegram_id, username, role) VALUES (2, 'bob', 'user')`); err != nil {
			return err
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("rollback transaction error = %v, want %v", err, rollbackErr)
	}

	var count int
	if err := s.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 1 {
		t.Fatalf("user count = %d, want 1 after rollback", count)
	}
}

func TestSQLiteFileURIWindowsPaths(t *testing.T) {
	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "drive path",
			path: `C:\Users\Alice\data\fsb.db`,
			want: "file:///C:/Users/Alice/data/fsb.db?" + sqlitePragmas,
		},
		{
			name: "drive path with spaces",
			path: `D:\Program Files\fsb data.db`,
			want: "file:///D:/Program%20Files/fsb%20data.db?" + sqlitePragmas,
		},
		{
			name: "lowercase drive letter",
			path: `c:\fsb.db`,
			want: "file:///c:/fsb.db?" + sqlitePragmas,
		},
		{
			name: "unix path",
			path: "/var/lib/fsb.db",
			want: "file:///var/lib/fsb.db?" + sqlitePragmas,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sqliteFileURI(tc.path); got != tc.want {
				t.Fatalf("sqliteFileURI(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	if _, err := Open(context.Background(), "  "); err == nil {
		t.Fatal("Open with empty path must fail")
	}
}

func TestCloseStopsPing(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "fsb.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Ping(ctx); err == nil {
		t.Fatal("Ping after Close must fail")
	}
}
