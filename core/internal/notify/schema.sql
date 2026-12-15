-- 通知的数据库（data/services.sqlite）：通知、渠道 endpoint、投递、inbound 路由和回执。
-- 表结构与旧引擎相同（去掉了对 users 表的外键，用户在 core 里）。

CREATE TABLE IF NOT EXISTS notification_endpoints (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL ,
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
    user_id INTEGER NOT NULL ,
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
    user_id INTEGER NOT NULL ,
    app_id TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    data_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(data_json)),
    created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_notifications_user
ON notifications(user_id, created_at DESC);

CREATE TABLE IF NOT EXISTS notification_quick_endpoints (
    user_id INTEGER PRIMARY KEY,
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

CREATE INDEX IF NOT EXISTS idx_inbound_receipts_received
ON inbound_receipts(received_at);
