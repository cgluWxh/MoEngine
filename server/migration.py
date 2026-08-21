from __future__ import annotations

import hashlib
import json
import sqlite3
import time
from contextlib import contextmanager
from dataclasses import asdict, dataclass, field
from pathlib import Path
from typing import Any

from server.auth import import_user
from server.db import Database
from server.file_metadata import inspect_file
from server.legacy import LegacyScanner


class MigrationError(RuntimeError):
    pass


@dataclass(slots=True)
class MigrationResult:
    users: int = 0
    spaces: int = 0
    user_records: int = 0
    share_spaces: int = 0
    share_records: int = 0
    files: int = 0
    merged_record_conflicts: int = 0
    final_server_seq: int = 0
    warnings: list[str] = field(default_factory=list)

    def to_dict(self) -> dict[str, Any]:
        return asdict(self)


class LegacyImporter:
    def __init__(
        self,
        *,
        source_dir: str | Path,
        target_path: str | Path,
        user_database_choices: dict[int, str] | None = None,
        user_database_merges: dict[int, tuple[str, ...]] | None = None,
    ) -> None:
        self.source_dir = Path(source_dir).resolve()
        self.target_path = Path(target_path).resolve()
        self.user_database_choices = user_database_choices or {}
        self.user_database_merges = user_database_merges or {}
        self.scanner = LegacyScanner(self.source_dir)

    def run(self) -> MigrationResult:
        if self.target_path.exists():
            raise MigrationError(f"Target already exists: {self.target_path}")
        partial_path = self.target_path.with_name(self.target_path.name + ".partial")
        if partial_path.exists():
            raise MigrationError(f"Partial target already exists: {partial_path}")

        selected_databases = self._select_user_databases()
        database = Database(partial_path)
        database.initialize()
        result = MigrationResult()
        now = int(time.time())

        with database.transaction(immediate=True) as connection:
            result.users = self._import_users(connection, now)
            result.spaces += self._create_user_spaces(connection, now)
            sequence = self._import_user_records(connection, selected_databases, result)
            sequence = self._import_shares(connection, sequence, result, now)
            result.files = self._import_files(connection, now, result)
            connection.execute(
                "UPDATE sync_clock SET current_seq = ? WHERE id = 1",
                (sequence,),
            )
            result.final_server_seq = sequence

        self._prepare_for_atomic_move(database)
        partial_path.replace(self.target_path)
        return result

    @staticmethod
    def _prepare_for_atomic_move(database: Database) -> None:
        connection = database.connect()
        try:
            connection.execute("PRAGMA wal_checkpoint(TRUNCATE)")
            connection.execute("PRAGMA journal_mode = DELETE")
        finally:
            connection.close()

    def _select_user_databases(self) -> list[tuple[int, tuple[Path, ...]]]:
        groups: dict[int, list[Path]] = {}
        for path in sorted((self.source_dir / "user").glob("*.db")):
            try:
                groups.setdefault(int(path.stem), []).append(path)
            except ValueError as exc:
                raise MigrationError(f"Invalid user database filename: {path.name}") from exc

        selected: list[tuple[int, tuple[Path, ...]]] = []
        for user_id, paths in sorted(groups.items()):
            if len(paths) == 1:
                selected.append((user_id, (paths[0],)))
                continue
            requested = self.user_database_choices.get(user_id)
            requested_merge = self.user_database_merges.get(user_id)
            if requested and requested_merge:
                raise MigrationError(
                    f"User {user_id} cannot use both a preferred database and a merge"
                )
            if requested_merge:
                by_name = {path.name: path for path in paths}
                if set(requested_merge) != set(by_name):
                    names = ", ".join(path.name for path in paths)
                    raise MigrationError(
                        f"Merge for user {user_id} must name every database exactly once. "
                        f"Available: {names}"
                    )
                selected.append((user_id, tuple(by_name[name] for name in requested_merge)))
                continue
            matches = [path for path in paths if path.name == requested]
            if len(matches) != 1:
                names = ", ".join(path.name for path in paths)
                raise MigrationError(
                    f"Multiple databases map to user {user_id}: {names}. "
                    f"Choose one explicitly with {user_id}=filename.db."
                )
            selected.append((user_id, (matches[0],)))
        return selected

    def _import_users(self, connection: sqlite3.Connection, now: int) -> int:
        path = self.source_dir / "users.db"
        with self._read_only(path) as source:
            rows = source.execute("SELECT id, username, password FROM users ORDER BY id").fetchall()
        for row in rows:
            import_user(
                connection,
                user_id=int(row["id"]),
                username=row["username"],
                password_hash=row["password"],
                created_at=now,
            )
        return len(rows)

    @staticmethod
    def _create_user_spaces(connection: sqlite3.Connection, now: int) -> int:
        users = connection.execute("SELECT id FROM users ORDER BY id").fetchall()
        for row in users:
            user_id = int(row["id"])
            connection.execute(
                """
                INSERT INTO spaces(
                    app_id, id, owner_user_id, access_mode,
                    metadata_json, created_at, updated_at
                ) VALUES ('notekit', ?, ?, 'private', '{}', ?, ?)
                """,
                (f"user:{user_id}", user_id, now, now),
            )
        return len(users)

    def _import_user_records(
        self,
        connection: sqlite3.Connection,
        selected_databases: list[tuple[int, tuple[Path, ...]]],
        result: MigrationResult,
    ) -> int:
        sequence = 0
        for user_id, paths in selected_databases:
            merged: dict[tuple[str, str, str], dict[str, Any]] = {}
            for source_priority, path in enumerate(paths):
                with self._read_only(path) as source:
                    tables = self._tables(source)
                    for table in tables:
                        parsed = self._parse_legacy_table(table)
                        if parsed is None:
                            result.warnings.append(f"Skipped unknown table {path.name}:{table}")
                            continue
                        namespace, collection = parsed
                        primary_key = self._primary_key(source, table)
                        quoted_table = self._quote_identifier(table)
                        quoted_key = self._quote_identifier(primary_key)
                        rows = source.execute(
                            f"""
                            SELECT {quoted_key} AS record_key, updated, data, status
                            FROM {quoted_table}
                            ORDER BY updated, {quoted_key}
                            """
                        ).fetchall()
                        for row in rows:
                            record_key = str(row["record_key"])
                            identity = (namespace, collection, record_key)
                            synced_at = int(row["updated"] or 0)
                            candidate = {
                                "namespace": namespace,
                                "collection": collection,
                                "record_key": record_key,
                                "synced_at": synced_at,
                                "data": row["data"],
                                "status": int(row["status"] or 0),
                                "source_priority": source_priority,
                            }
                            previous = merged.get(identity)
                            if previous is not None:
                                result.merged_record_conflicts += 1
                            if previous is None or (
                                candidate["synced_at"], candidate["source_priority"]
                            ) >= (
                                previous["synced_at"], previous["source_priority"]
                            ):
                                merged[identity] = candidate

            ordered = sorted(
                merged.values(),
                key=lambda item: (
                    item["namespace"],
                    item["collection"],
                    item["synced_at"],
                    item["record_key"],
                ),
            )
            for item in ordered:
                sequence += 1
                value = json.loads(item["data"])
                synced_at = item["synced_at"]
                status = item["status"]
                connection.execute(
                    """
                    INSERT INTO records(
                        app_id, space_id, namespace, collection, record_key,
                        value_json, status, server_seq, created_at, synced_at, deleted_at
                    ) VALUES ('notekit', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        f"user:{user_id}",
                        item["namespace"],
                        item["collection"],
                        item["record_key"],
                        item["data"],
                        status,
                        sequence,
                        self._int_timestamp(value.get("created"), synced_at),
                        synced_at,
                        synced_at if status == -2 else None,
                    ),
                )
                result.user_records += 1
        return sequence

    def _import_shares(
        self,
        connection: sqlite3.Connection,
        sequence: int,
        result: MigrationResult,
        now: int,
    ) -> int:
        path = self.source_dir / "share.db"
        if not path.exists():
            return sequence
        with self._read_only(path) as source:
            metadata_by_id = {
                row["share_id"]: dict(row)
                for row in source.execute("SELECT * FROM shares_metadata")
            }
            share_tables = [name for name in self._tables(source) if name.startswith("share_")]
            for table in share_tables:
                share_id = table.removeprefix("share_")
                metadata = metadata_by_id.get(share_id)
                quoted = self._quote_identifier(table)
                rows = source.execute(
                    f"SELECT ky, updated, data, status FROM {quoted} ORDER BY updated, ky"
                ).fetchall()
                if metadata is None and not rows:
                    result.warnings.append(f"Skipped empty share without metadata: {share_id}")
                    continue
                if metadata is None:
                    raise MigrationError(f"Share has records but no metadata: {share_id}")

                owner_user_id = int(metadata["source_user_id"])
                space_id = f"share:{share_id}"
                space_metadata = json.dumps(
                    {
                        "_moengine_kind": "share",
                        "root_record_key": metadata["root_node_ky"],
                        "title": metadata["root_node_content"],
                    },
                    ensure_ascii=False,
                    separators=(",", ":"),
                )
                connection.execute(
                    """
                    INSERT INTO spaces(
                        app_id, id, owner_user_id, access_mode, public_key,
                        metadata_json, created_at, updated_at
                    ) VALUES ('notekit', ?, ?, 'public_read', ?, ?, ?, ?)
                    """,
                    (
                        space_id,
                        owner_user_id,
                        share_id,
                        space_metadata,
                        int(metadata["created_at"] or now),
                        int(metadata["updated_at"] or now),
                    ),
                )
                result.share_spaces += 1

                for row in rows:
                    sequence += 1
                    status = int(row["status"] or 0)
                    synced_at = int(row["updated"] or 0)
                    value = json.loads(row["data"])
                    connection.execute(
                        """
                        INSERT INTO records(
                            app_id, space_id, namespace, collection, record_key,
                            value_json, status, server_seq, created_at, synced_at, deleted_at
                        ) VALUES ('notekit', ?, 'document', 'node', ?, ?, ?, ?, ?, ?, ?)
                        """,
                        (
                            space_id,
                            str(row["ky"]),
                            row["data"],
                            status,
                            sequence,
                            self._int_timestamp(value.get("created"), synced_at),
                            synced_at,
                            synced_at if status == -2 else None,
                        ),
                    )
                    result.share_records += 1
        return sequence

    def _import_files(
        self,
        connection: sqlite3.Connection,
        imported_at: int,
        result: MigrationResult,
    ) -> int:
        imported = 0
        rows = connection.execute(
            """
            SELECT r.value_json, r.status, s.owner_user_id
            FROM records r
            JOIN spaces s ON s.app_id = r.app_id AND s.id = r.space_id
            WHERE r.app_id = 'notekit'
              AND r.collection = 'file'
              AND s.owner_user_id IS NOT NULL
            ORDER BY s.owner_user_id, r.namespace, r.record_key
            """
        ).fetchall()
        for row in rows:
            user_id = int(row["owner_user_id"])
            record = json.loads(row["value_json"])
            info = record.get("fileInfo")
            if not isinstance(info, dict) or not isinstance(info.get("path"), str):
                result.warnings.append(f"Skipped malformed file record for user {user_id}")
                continue
            path = self.scanner.resolve_legacy_path(info["path"])
            if not path.is_file():
                raise MigrationError(f"File metadata points to a missing file: {info['path']}")
            inspected = inspect_file(
                path,
                data_root=self.source_dir,
                owner_user_id=user_id,
                legacy_info=info,
            )
            file_id = self._file_id(user_id, inspected.content_hash, inspected.storage_key)
            metadata_json = json.dumps(
                {
                    **inspected.metadata,
                    "legacy_record_created_at": record.get("created"),
                    "legacy_record_updated_at": record.get("updated"),
                },
                ensure_ascii=False,
                separators=(",", ":"),
                default=str,
            )
            connection.execute(
                """
                INSERT INTO files(
                    id, created_by_app_id, owner_user_id, uploaded_by_user_id,
                    space_id, storage_backend, storage_key, legacy_path,
                    original_name, extension, mime_type, size_bytes,
                    hash_algorithm, content_hash, width, height,
                    created_at, modified_at, source_created_at, source_modified_at,
                    imported_at, metadata_json, status
                ) VALUES (?, 'notekit', ?, ?, ?, 'local', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    file_id,
                    user_id,
                    user_id,
                    inspected.space_id,
                    inspected.storage_key,
                    inspected.legacy_path,
                    inspected.original_name,
                    inspected.extension,
                    inspected.mime_type,
                    inspected.size_bytes,
                    inspected.hash_algorithm,
                    inspected.content_hash,
                    inspected.width,
                    inspected.height,
                    self._int_timestamp(record.get("created"), imported_at),
                    inspected.modified_at,
                    inspected.source_created_at,
                    inspected.source_modified_at,
                    imported_at,
                    metadata_json,
                    int(row["status"] or 0),
                ),
            )
            imported += 1
        return imported

    @staticmethod
    def _file_id(user_id: int, content_hash: str, storage_key: str) -> str:
        suffix = hashlib.sha256(storage_key.encode("utf-8")).hexdigest()[:12]
        return f"nk_{user_id}_{content_hash}_{suffix}"

    @staticmethod
    def _parse_legacy_table(table: str) -> tuple[str, str] | None:
        for collection in ("node", "prefer", "file"):
            suffix = f"-{collection}"
            if table.endswith(suffix):
                return table[: -len(suffix)], collection
        return None

    @staticmethod
    def _primary_key(connection: sqlite3.Connection, table: str) -> str:
        rows = connection.execute(
            f"PRAGMA table_info({LegacyImporter._quote_identifier(table)})"
        ).fetchall()
        primary = [row["name"] for row in rows if row["pk"]]
        if len(primary) != 1:
            raise MigrationError(f"Expected one primary key in table {table}")
        return primary[0]

    @staticmethod
    def _tables(connection: sqlite3.Connection) -> list[str]:
        return [
            row["name"]
            for row in connection.execute(
                """
                SELECT name FROM sqlite_master
                WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
                ORDER BY name
                """
            )
        ]

    @staticmethod
    @contextmanager
    def _read_only(path: Path):
        connection = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
        connection.row_factory = sqlite3.Row
        try:
            yield connection
        finally:
            connection.close()

    @staticmethod
    def _quote_identifier(value: str) -> str:
        return '"' + value.replace('"', '""') + '"'

    @staticmethod
    def _int_timestamp(value: Any, fallback: int) -> int:
        if isinstance(value, bool):
            return fallback
        if isinstance(value, (int, float)):
            return int(value)
        return fallback
