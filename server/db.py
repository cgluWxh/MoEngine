from __future__ import annotations

import sqlite3
from contextlib import contextmanager
from pathlib import Path
from typing import Iterator


class Database:
    def __init__(self, path: str | Path) -> None:
        self.path = Path(path)

    def connect(self) -> sqlite3.Connection:
        self.path.parent.mkdir(parents=True, exist_ok=True)
        connection = sqlite3.connect(self.path, timeout=10)
        connection.row_factory = sqlite3.Row
        connection.execute("PRAGMA foreign_keys = ON")
        connection.execute("PRAGMA busy_timeout = 10000")
        connection.execute("PRAGMA journal_mode = WAL")
        return connection

    def initialize(self) -> None:
        schema_path = Path(__file__).with_name("schema.sql")
        connection = self.connect()
        try:
            connection.executescript(schema_path.read_text(encoding="utf-8"))
            columns = {
                row["name"] for row in connection.execute("PRAGMA table_info(files)")
            }
            if "deleted_at" not in columns:
                connection.execute("ALTER TABLE files ADD COLUMN deleted_at INTEGER")
            connection.execute(
                "CREATE INDEX IF NOT EXISTS idx_files_deleted "
                "ON files(status, deleted_at) WHERE status = -2"
                )
            job_columns = {
                row["name"] for row in connection.execute("PRAGMA table_info(jobs)")
            }
            for name in ("source_key", "source_slot"):
                if name not in job_columns:
                    connection.execute(f"ALTER TABLE jobs ADD COLUMN {name} TEXT")
            connection.execute(
                "CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_source "
                "ON jobs(app_id, owner_user_id, source_key, source_slot) "
                "WHERE source_key IS NOT NULL AND source_slot IS NOT NULL"
            )
            endpoint_columns = {
                row["name"]
                for row in connection.execute("PRAGMA table_info(notification_endpoints)")
            }
            endpoint_additions = {
                "app_id": "TEXT NOT NULL DEFAULT 'moengine-console'",
                "channel_instance_id": "TEXT NOT NULL DEFAULT 'default'",
                "device_name": "TEXT NOT NULL DEFAULT ''",
                "capabilities_json": "TEXT NOT NULL DEFAULT '[\"outbound\"]'",
                "updated_at": "INTEGER NOT NULL DEFAULT 0",
            }
            for name, definition in endpoint_additions.items():
                if name not in endpoint_columns:
                    connection.execute(
                        f"ALTER TABLE notification_endpoints ADD COLUMN {name} {definition}"
                    )
            connection.commit()
        finally:
            connection.close()

    @contextmanager
    def transaction(self, *, immediate: bool = False) -> Iterator[sqlite3.Connection]:
        connection = self.connect()
        try:
            connection.execute("BEGIN IMMEDIATE" if immediate else "BEGIN")
            yield connection
            connection.commit()
        except Exception:
            connection.rollback()
            raise
        finally:
            connection.close()

    @contextmanager
    def reading(self) -> Iterator[sqlite3.Connection]:
        connection = self.connect()
        try:
            yield connection
        finally:
            connection.close()
