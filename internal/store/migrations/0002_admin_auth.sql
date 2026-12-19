CREATE TABLE admin_login_codes (
    code_hash TEXT PRIMARY KEY CHECK (length(code_hash) > 0),
    user_id INTEGER NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('user', 'admin', 'owner')),
    expires_at INTEGER NOT NULL,
    used_at INTEGER,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX idx_admin_login_codes_expires_at ON admin_login_codes(expires_at);
