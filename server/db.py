from __future__ import annotations

import sqlite3
import json
from contextlib import contextmanager
from pathlib import Path
from typing import Iterator

from server.grants import AccessGrantStore, key_hash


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
            if "object_id" not in columns:
                connection.execute(
                    "ALTER TABLE files ADD COLUMN object_id TEXT REFERENCES file_objects(id)"
                )
            connection.execute(
                "CREATE INDEX IF NOT EXISTS idx_files_deleted "
                "ON files(status, deleted_at) WHERE status = -2"
                )
            connection.execute(
                "CREATE INDEX IF NOT EXISTS idx_files_object ON files(object_id)"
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
            self._migrate_share_storage(connection)
            self._normalize_share_metadata(connection)
            connection.commit()
        finally:
            connection.close()

    @staticmethod
    def _migrate_share_storage(connection: sqlite3.Connection) -> None:
        tables = {row["name"] for row in connection.execute(
            "SELECT name FROM sqlite_master WHERE type='table'"
        )}
        grants = AccessGrantStore()
        if "shares" in tables:
            for share in connection.execute("SELECT * FROM shares").fetchall():
                share_id = str(share["id"])
                space_id = f"share:{share_id}"
                metadata = json.loads(share["metadata_json"])
                metadata["_moengine_kind"] = "share"
                metadata["root_record_key"] = str(share["root_key"])
                connection.execute(
                    """INSERT INTO spaces(app_id,id,owner_user_id,access_mode,public_key,
                         metadata_json,created_at,updated_at)
                       VALUES (?, ?, ?, 'public_read', ?, ?, ?, ?)
                       ON CONFLICT(app_id,id) DO UPDATE SET owner_user_id=excluded.owner_user_id,
                         access_mode='public_read',public_key=excluded.public_key,
                         metadata_json=excluded.metadata_json,updated_at=excluded.updated_at""",
                    (share["app_id"], space_id, share["owner_user_id"], share_id,
                     json.dumps(metadata, ensure_ascii=False, separators=(",", ":")),
                     share["created_at"], share["updated_at"]),
                )
                connection.execute("DELETE FROM records WHERE app_id=? AND space_id=?", (share["app_id"], space_id))
                old_records = connection.execute(
                    "SELECT * FROM share_records WHERE app_id=? AND share_id=? ORDER BY sort_order",
                    (share["app_id"], share_id),
                ).fetchall()
                current = int(connection.execute("SELECT current_seq FROM sync_clock WHERE id=1").fetchone()["current_seq"])
                connection.execute("UPDATE sync_clock SET current_seq=? WHERE id=1", (current + len(old_records),))
                connection.executemany(
                    """INSERT INTO records(app_id,space_id,namespace,collection,record_key,
                         value_json,status,server_seq,created_at,synced_at,deleted_at)
                       VALUES (?, ?, 'document', 'node', ?, ?, 0, ?, ?, ?, NULL)""",
                    ((share["app_id"], space_id, row["record_key"], row["value_json"],
                      current + index + 1, share["created_at"], share["updated_at"])
                     for index, row in enumerate(old_records)),
                )
                old_files = connection.execute(
                    "SELECT file_id FROM share_files WHERE app_id=? AND share_id=?",
                    (share["app_id"], share_id),
                ).fetchall()
                grants.replace_rules(
                    connection, app_id=str(share["app_id"]),
                    owner_user_id=int(share["owner_user_id"]), access_key=share_id,
                    purpose="share",
                    rules=(("file", str(row["file_id"]), "read") for row in old_files),
                )

        # Legacy imported shares already live in public spaces. Create a grant
        # for each and infer file rules from embedded file ids and legacy paths.
        public_spaces = connection.execute(
            "SELECT * FROM spaces WHERE access_mode='public_read' AND public_key IS NOT NULL"
        ).fetchall()
        for space in public_spaces:
            exists = connection.execute(
                "SELECT 1 FROM access_grants WHERE app_id=? AND key_hash=?",
                (space["app_id"], key_hash(str(space["public_key"]))),
            ).fetchone()
            if exists is not None:
                continue
            ids: set[str] = set()
            paths: set[str] = set()
            for row in connection.execute(
                "SELECT value_json FROM records WHERE app_id=? AND space_id=? AND value_json IS NOT NULL",
                (space["app_id"], space["id"]),
            ).fetchall():
                _collect_file_references(json.loads(row["value_json"]), ids, paths)
            if paths:
                marks = ",".join("?" for _ in paths)
                matched = connection.execute(
                    f"""SELECT id FROM files WHERE created_by_app_id=? AND owner_user_id=?
                         AND status!=-2 AND legacy_path IN ({marks})""",
                    (space["app_id"], space["owner_user_id"], *sorted(paths)),
                ).fetchall()
                ids.update(str(row["id"]) for row in matched)
            if ids:
                marks = ",".join("?" for _ in ids)
                matched = connection.execute(
                    f"""SELECT id FROM files WHERE created_by_app_id=? AND owner_user_id=?
                         AND status!=-2 AND id IN ({marks})""",
                    (space["app_id"], space["owner_user_id"], *sorted(ids)),
                ).fetchall()
                ids = {str(row["id"]) for row in matched}
            grants.replace_rules(
                connection, app_id=str(space["app_id"]),
                owner_user_id=int(space["owner_user_id"]),
                access_key=str(space["public_key"]), purpose="share",
                rules=(("file", file_id, "read") for file_id in sorted(ids)),
            )

        for table in ("share_files", "share_records", "shares"):
            if table in tables:
                connection.execute(f"DROP TABLE {table}")

    @staticmethod
    def _normalize_share_metadata(connection: sqlite3.Connection) -> None:
        rows = connection.execute(
            """
            SELECT app_id, id, metadata_json FROM spaces
            WHERE access_mode='public_read'
              AND json_extract(metadata_json, '$.root_record_key') IS NOT NULL
              AND json_type(metadata_json, '$.preview') IS NOT NULL
            """
        ).fetchall()
        for row in rows:
            metadata = json.loads(row["metadata_json"])
            preview = metadata.pop("preview", None)
            if "title" not in metadata and isinstance(preview, str):
                metadata["title"] = preview
            metadata["_moengine_kind"] = "share"
            connection.execute(
                "UPDATE spaces SET metadata_json=? WHERE app_id=? AND id=?",
                (
                    json.dumps(metadata, ensure_ascii=False, separators=(",", ":")),
                    row["app_id"],
                    row["id"],
                ),
            )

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


def _collect_file_references(value: object, ids: set[str], paths: set[str]) -> None:
    if isinstance(value, list):
        for child in value:
            _collect_file_references(child, ids, paths)
        return
    if not isinstance(value, dict):
        return
    for name, child in value.items():
        if name == "fileId" and isinstance(child, str) and child:
            ids.add(child)
        elif name in {"path", "src"} and isinstance(child, str):
            normalized = child.lstrip("/")
            if normalized.startswith("v2/"):
                normalized = normalized[3:]
            if normalized and not normalized.startswith(
                ("http://", "https://", "blob:", "data:", "//", "__moengine/")
            ):
                paths.add(normalized)
        else:
            _collect_file_references(child, ids, paths)
