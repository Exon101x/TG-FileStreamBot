CREATE TABLE users (
    telegram_id INTEGER PRIMARY KEY,
    username TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL DEFAULT 'user' CHECK (role IN ('user', 'admin', 'owner')),
    blocked INTEGER NOT NULL DEFAULT 0 CHECK (blocked IN (0, 1)),
    daily_link_limit INTEGER NOT NULL DEFAULT 0 CHECK (daily_link_limit >= 0),
    daily_byte_limit INTEGER NOT NULL DEFAULT 0 CHECK (daily_byte_limit >= 0),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE TABLE links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    token_hash TEXT NOT NULL UNIQUE CHECK (length(token_hash) > 0),
    message_id INTEGER NOT NULL CHECK (message_id > 0),
    owner_id INTEGER NOT NULL DEFAULT 0,
    file_id INTEGER NOT NULL DEFAULT 0,
    file_name TEXT NOT NULL DEFAULT '',
    mime_type TEXT NOT NULL DEFAULT '',
    file_size INTEGER NOT NULL DEFAULT 0 CHECK (file_size >= 0),
    pin_hash TEXT NOT NULL DEFAULT '',
    expires_at INTEGER,
    max_downloads INTEGER NOT NULL DEFAULT 0 CHECK (max_downloads >= 0),
    download_count INTEGER NOT NULL DEFAULT 0 CHECK (download_count >= 0),
    bytes_served INTEGER NOT NULL DEFAULT 0 CHECK (bytes_served >= 0),
    revoked_at INTEGER,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    last_access_at INTEGER
);

CREATE INDEX idx_links_message_id ON links(message_id);
CREATE INDEX idx_links_owner_id ON links(owner_id);

CREATE TABLE download_sessions (
    link_id INTEGER NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    session_hash TEXT NOT NULL CHECK (length(session_hash) > 0),
    bytes_served INTEGER NOT NULL DEFAULT 0 CHECK (bytes_served >= 0),
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    expires_at INTEGER NOT NULL,
    PRIMARY KEY (link_id, session_hash)
);

CREATE INDEX idx_download_sessions_expires_at ON download_sessions(expires_at);

CREATE TABLE usage_daily (
    user_id INTEGER NOT NULL,
    day TEXT NOT NULL,
    links_created INTEGER NOT NULL DEFAULT 0 CHECK (links_created >= 0),
    bytes_served INTEGER NOT NULL DEFAULT 0 CHECK (bytes_served >= 0),
    PRIMARY KEY (user_id, day)
);

CREATE TABLE admin_sessions (
    session_hash TEXT PRIMARY KEY CHECK (length(session_hash) > 0),
    user_id INTEGER NOT NULL,
    csrf_token TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    expires_at INTEGER NOT NULL
);

CREATE INDEX idx_admin_sessions_expires_at ON admin_sessions(expires_at);
