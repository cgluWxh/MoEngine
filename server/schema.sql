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

CREATE TABLE IF NOT EXISTS account_auth_codes (
    code_hash TEXT PRIMARY KEY,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_account_auth_codes_expiry
ON account_auth_codes(expires_at);

CREATE TABLE IF NOT EXISTS user_sso_versions (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    version INTEGER NOT NULL DEFAULT 1
);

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

CREATE TABLE IF NOT EXISTS file_objects (
    id TEXT PRIMARY KEY,
    storage_backend TEXT NOT NULL,
    storage_key TEXT NOT NULL,
    hash_algorithm TEXT NOT NULL,
    content_hash TEXT NOT NULL,
    size_bytes INTEGER NOT NULL CHECK(size_bytes >= 0),
    created_at INTEGER NOT NULL,
    UNIQUE(storage_backend, hash_algorithm, content_hash),
    UNIQUE(storage_backend, storage_key)
);

CREATE TABLE IF NOT EXISTS files (
    id TEXT PRIMARY KEY,
    created_by_app_id TEXT NOT NULL,
    owner_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    uploaded_by_user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    space_id TEXT NOT NULL,
    object_id TEXT NOT NULL REFERENCES file_objects(id),
    legacy_path TEXT,
    original_name TEXT NOT NULL,
    extension TEXT,
    mime_type TEXT NOT NULL,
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
    FOREIGN KEY(created_by_app_id, space_id) REFERENCES spaces(app_id, id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_files_usage
ON files(owner_user_id, created_by_app_id, status);

CREATE INDEX IF NOT EXISTS idx_files_object
ON files(object_id);

CREATE INDEX IF NOT EXISTS idx_files_deleted
ON files(status, deleted_at) WHERE status = -2;

CREATE TABLE IF NOT EXISTS access_grants (
    id TEXT PRIMARY KEY,
    app_id TEXT NOT NULL,
    owner_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    key_hash TEXT NOT NULL,
    purpose TEXT NOT NULL,
    expires_at INTEGER,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(app_id, key_hash)
);

CREATE INDEX IF NOT EXISTS idx_access_grants_owner
ON access_grants(owner_user_id, app_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS access_grant_rules (
    grant_id TEXT NOT NULL REFERENCES access_grants(id) ON DELETE CASCADE,
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    permission TEXT NOT NULL,
    PRIMARY KEY(grant_id, resource_type, resource_id, permission)
);

CREATE INDEX IF NOT EXISTS idx_access_grant_rules_resource
ON access_grant_rules(resource_type, resource_id, permission);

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
    source_key TEXT,
    source_slot TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_jobs_due
ON jobs(enabled, next_run_at, running_since);

CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_source
ON jobs(app_id, owner_user_id, source_key, source_slot)
WHERE source_key IS NOT NULL AND source_slot IS NOT NULL;

CREATE TABLE IF NOT EXISTS notification_endpoints (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    app_id TEXT NOT NULL DEFAULT 'moengine-console',
    channel TEXT NOT NULL,
    channel_instance_id TEXT NOT NULL DEFAULT 'default',
    device_name TEXT NOT NULL DEFAULT '',
    capabilities_json TEXT NOT NULL DEFAULT '["outbound"]' CHECK(json_valid(capabilities_json)),
    endpoint_json TEXT NOT NULL CHECK(json_valid(endpoint_json)),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    keep_alive INTEGER NOT NULL DEFAULT 0 CHECK(keep_alive IN (0, 1)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL DEFAULT 0,
    last_success_at INTEGER,
    last_failure_at INTEGER
);

CREATE INDEX IF NOT EXISTS idx_notification_endpoints_user
ON notification_endpoints(user_id, enabled, channel);

CREATE TABLE IF NOT EXISTS notification_endpoint_preferences (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    app_id TEXT NOT NULL,
    endpoint_id TEXT NOT NULL REFERENCES notification_endpoints(id) ON DELETE CASCADE,
    enabled INTEGER NOT NULL CHECK(enabled IN (0, 1)),
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, app_id, endpoint_id)
);

CREATE INDEX IF NOT EXISTS idx_notification_endpoint_preferences_source
ON notification_endpoint_preferences(user_id, app_id);

CREATE TABLE IF NOT EXISTS notifications (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    app_id TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    data_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(data_json)),
    created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_notifications_user
ON notifications(user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS user_settings (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    timezone TEXT NOT NULL DEFAULT 'UTC',
    updated_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS notification_quick_endpoints (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    last_used_at INTEGER
);

CREATE TABLE IF NOT EXISTS notification_deliveries (
    id TEXT PRIMARY KEY,
    notification_id TEXT NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
    endpoint_id TEXT NOT NULL REFERENCES notification_endpoints(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK(status IN ('pending', 'sending', 'delivered', 'retrying', 'failed', 'skipped')),
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_attempt_at INTEGER,
    locked_at INTEGER,
    provider_message_id TEXT,
    provider_response_json TEXT CHECK(provider_response_json IS NULL OR json_valid(provider_response_json)),
    last_error TEXT,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    delivered_at INTEGER,
    UNIQUE(notification_id, endpoint_id)
);

CREATE INDEX IF NOT EXISTS idx_notification_deliveries_due
ON notification_deliveries(status, next_attempt_at, locked_at);

CREATE TABLE IF NOT EXISTS inbound_routes (
    id TEXT PRIMARY KEY,
    endpoint_id TEXT NOT NULL REFERENCES notification_endpoints(id) ON DELETE CASCADE,
    prefix TEXT,
    target_app_id TEXT NOT NULL,
    handler_name TEXT NOT NULL,
    strip_prefix INTEGER NOT NULL DEFAULT 1 CHECK(strip_prefix IN (0, 1)),
    is_fallback INTEGER NOT NULL DEFAULT 0 CHECK(is_fallback IN (0, 1)),
    priority INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1 CHECK(enabled IN (0, 1)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_inbound_routes_fallback
ON inbound_routes(endpoint_id) WHERE is_fallback = 1;

CREATE INDEX IF NOT EXISTS idx_inbound_routes_endpoint
ON inbound_routes(endpoint_id, enabled, priority DESC);

CREATE TABLE IF NOT EXISTS inbound_receipts (
    id TEXT PRIMARY KEY,
    channel TEXT NOT NULL,
    endpoint_id TEXT NOT NULL REFERENCES notification_endpoints(id) ON DELETE CASCADE,
    external_message_id TEXT NOT NULL,
    received_at INTEGER NOT NULL,
    route_id TEXT REFERENCES inbound_routes(id) ON DELETE SET NULL,
    status TEXT NOT NULL,
    error TEXT,
    UNIQUE(channel, endpoint_id, external_message_id)
);
