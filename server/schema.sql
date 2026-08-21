PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS users (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS access_tokens (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    device_name TEXT,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    last_used_at INTEGER,
    revoked_at INTEGER
);

CREATE INDEX IF NOT EXISTS idx_access_tokens_user
ON access_tokens(user_id, revoked_at);

CREATE TABLE IF NOT EXISTS authorization_codes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    code_hash TEXT NOT NULL UNIQUE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    app_id TEXT NOT NULL,
    callback_url TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at INTEGER
);

CREATE INDEX IF NOT EXISTS idx_authorization_codes_expiry
ON authorization_codes(expires_at, used_at);

CREATE TABLE IF NOT EXISTS spaces (
    app_id TEXT NOT NULL,
    id TEXT NOT NULL,
    owner_user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
    access_mode TEXT NOT NULL CHECK(access_mode IN ('private', 'public_read', 'public_rw')),
    public_key TEXT,
    metadata_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(metadata_json)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY(app_id, id),
    UNIQUE(app_id, public_key)
);

CREATE INDEX IF NOT EXISTS idx_spaces_owner
ON spaces(owner_user_id, app_id);

CREATE TABLE IF NOT EXISTS sync_clock (
    id INTEGER PRIMARY KEY CHECK(id = 1),
    current_seq INTEGER NOT NULL
);

INSERT OR IGNORE INTO sync_clock(id, current_seq) VALUES (1, 0);

CREATE TABLE IF NOT EXISTS records (
    app_id TEXT NOT NULL,
    space_id TEXT NOT NULL,
    namespace TEXT NOT NULL,
    collection TEXT NOT NULL,
    record_key TEXT NOT NULL,
    value_json TEXT CHECK(value_json IS NULL OR json_valid(value_json)),
    status INTEGER NOT NULL DEFAULT 0,
    server_seq INTEGER NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    synced_at INTEGER NOT NULL,
    deleted_at INTEGER,
    PRIMARY KEY(app_id, space_id, namespace, collection, record_key),
    FOREIGN KEY(app_id, space_id) REFERENCES spaces(app_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_records_sync
ON records(app_id, space_id, server_seq);

CREATE INDEX IF NOT EXISTS idx_records_tombstones
ON records(status, deleted_at) WHERE status = -2;

CREATE TABLE IF NOT EXISTS files (
    id TEXT PRIMARY KEY,
    created_by_app_id TEXT NOT NULL,
    owner_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    uploaded_by_user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    space_id TEXT NOT NULL,
    storage_backend TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    legacy_path TEXT,
    original_name TEXT NOT NULL,
    extension TEXT,
    mime_type TEXT NOT NULL,
    size_bytes INTEGER NOT NULL CHECK(size_bytes >= 0),
    hash_algorithm TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    width INTEGER,
    height INTEGER,
    created_at INTEGER NOT NULL,
    modified_at INTEGER,
    source_created_at INTEGER,
    source_modified_at INTEGER,
    imported_at INTEGER,
    metadata_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(metadata_json)),
    status INTEGER NOT NULL DEFAULT 0,
    deleted_at INTEGER,
    UNIQUE(owner_user_id, storage_backend, storage_key),
    FOREIGN KEY(created_by_app_id, space_id) REFERENCES spaces(app_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_files_usage
ON files(owner_user_id, created_by_app_id, status, size_bytes);

CREATE TABLE IF NOT EXISTS jobs (
    id TEXT PRIMARY KEY,
    app_id TEXT NOT NULL,
    handler_name TEXT NOT NULL,
    owner_user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
    schedule_type TEXT NOT NULL,
    schedule_json TEXT NOT NULL CHECK(json_valid(schedule_json)),
    payload_json TEXT NOT NULL CHECK(json_valid(payload_json)),
    next_run_at INTEGER,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    running_since INTEGER,
    last_run_at INTEGER,
    last_result_json TEXT CHECK(last_result_json IS NULL OR json_valid(last_result_json)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_jobs_due
ON jobs(enabled, next_run_at, running_since);

CREATE TABLE IF NOT EXISTS notification_endpoints (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    channel TEXT NOT NULL,
    endpoint_json TEXT NOT NULL CHECK(json_valid(endpoint_json)),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    created_at INTEGER NOT NULL,
    last_success_at INTEGER,
    last_failure_at INTEGER
);
