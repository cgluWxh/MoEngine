from __future__ import annotations

import json
import sqlite3
import time
from dataclasses import dataclass
from typing import Any, Callable, Iterable, Mapping

from server.db import Database


class RecordError(ValueError):
    pass


class SpaceNotFound(RecordError):
    pass


class AccessDenied(RecordError):
    pass


def authorize_space(
    *,
    space: sqlite3.Row,
    principal_user_id: int | None,
    wants_write: bool,
) -> None:
    is_owner = (
        principal_user_id is not None
        and principal_user_id == space["owner_user_id"]
    )
    mode = space["access_mode"]
    if mode == "private" and not is_owner:
        raise AccessDenied("This space is private")
    if mode == "public_read" and wants_write and not is_owner:
        raise AccessDenied("This public space is read-only")
    if mode not in {"private", "public_read", "public_rw"}:
        raise AccessDenied("Unsupported space access mode")


@dataclass(frozen=True, slots=True)
class RecordWrite:
    namespace: str
    collection: str
    key: str
    value: Any
    status: int = 0


@dataclass(frozen=True, slots=True)
class RecordProjectionContext:
    connection: sqlite3.Connection
    app_id: str
    space_id: str
    owner_user_id: int | None
    access_mode: str
    services: Mapping[str, Any]


RecordProjector = Callable[[RecordProjectionContext, RecordWrite], None]


@dataclass(frozen=True, slots=True)
class SyncPage:
    saved: tuple[dict[str, Any], ...]
    changes: tuple[dict[str, Any], ...]
    next_cursor: int
    has_more: bool
    server_time: int


class RecordStore:
    def __init__(self, database: Database, *, max_batch_size: int = 1000) -> None:
        self.database = database
        self.max_batch_size = max_batch_size

    def ensure_private_space(self, app_id: str, user_id: int) -> str:
        space_id = f"user:{user_id}"
        now = int(time.time())
        with self.database.transaction() as connection:
            connection.execute(
                """
                INSERT OR IGNORE INTO spaces(
                    app_id, id, owner_user_id, access_mode,
                    metadata_json, created_at, updated_at
                ) VALUES (?, ?, ?, 'private', '{}', ?, ?)
                """,
                (app_id, space_id, user_id, now, now),
            )
        return space_id

    def sync(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        space_id: str | None,
        cursor: int,
        limit: int,
        items: Iterable[RecordWrite],
        read: bool = True,
        projector: RecordProjector | None = None,
        projection_services: Mapping[str, Any] | None = None,
    ) -> SyncPage:
        writes = tuple(items)
        if cursor < 0:
            raise RecordError("cursor must be non-negative")
        if limit < 1 or limit > self.max_batch_size:
            raise RecordError(f"limit must be between 1 and {self.max_batch_size}")
        if len(writes) > self.max_batch_size:
            raise RecordError(f"items cannot exceed {self.max_batch_size}")
        if not isinstance(read, bool):
            raise RecordError("read must be a boolean")

        if space_id is None:
            if principal_user_id is None:
                raise AccessDenied("Authentication is required for the default space")
            space_id = self.ensure_private_space(app_id, principal_user_id)

        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            space = self._get_space(connection, app_id, space_id)
            self._authorize(
                space=space,
                principal_user_id=principal_user_id,
                wants_write=bool(writes),
            )
            if read and not self._is_enumerable(space):
                raise AccessDenied("This space does not allow enumerating its records")
            self._validate_writes(writes)
            saved = self._write_records(
                connection,
                app_id=app_id,
                space_id=space_id,
                space=space,
                writes=writes,
                now=now,
                projector=projector,
                projection_services=projection_services,
            )

            if read:
                rows = connection.execute(
                    """
                    SELECT namespace, collection, record_key, value_json,
                           status, server_seq, synced_at
                    FROM records
                    WHERE app_id = ? AND space_id = ? AND server_seq > ?
                    ORDER BY server_seq ASC
                    LIMIT ?
                    """,
                    (app_id, space_id, cursor, limit + 1),
                ).fetchall()
            else:
                rows = ()

        has_more = len(rows) > limit
        page_rows = rows[:limit]
        changes = tuple(self._row_to_change(row) for row in page_rows)
        next_cursor = page_rows[-1]["server_seq"] if page_rows else cursor
        return SyncPage(
            saved=tuple(saved),
            changes=changes,
            next_cursor=next_cursor,
            has_more=has_more,
            server_time=now,
        )

    def write(
        self,
        *,
        app_id: str,
        principal_user_id: int,
        space_id: str | None,
        items: Iterable[RecordWrite],
        projector: RecordProjector | None = None,
        projection_services: Mapping[str, Any] | None = None,
    ) -> tuple[dict[str, Any], ...]:
        writes = tuple(items)
        if not writes:
            return ()
        if len(writes) > self.max_batch_size:
            raise RecordError(f"items cannot exceed {self.max_batch_size}")
        if space_id is None:
            space_id = self.ensure_private_space(app_id, principal_user_id)
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            space = self._get_space(connection, app_id, space_id)
            self._authorize(
                space=space,
                principal_user_id=principal_user_id,
                wants_write=True,
            )
            self._validate_writes(writes)
            saved = self._write_records(
                connection,
                app_id=app_id,
                space_id=space_id,
                space=space,
                writes=writes,
                now=now,
                projector=projector,
                projection_services=projection_services,
            )
        return tuple(saved)

    def _write_records(
        self,
        connection: sqlite3.Connection,
        *,
        app_id: str,
        space_id: str,
        space: sqlite3.Row,
        writes: tuple[RecordWrite, ...],
        now: int,
        projector: RecordProjector | None,
        projection_services: Mapping[str, Any] | None,
    ) -> list[dict[str, Any]]:
        saved: list[dict[str, Any]] = []
        first_sequence = self._allocate_sequences(connection, len(writes))
        for offset, item in enumerate(writes):
            sequence = first_sequence + offset
            deleted_at = now if item.status == -2 else None
            serialized = json.dumps(item.value, ensure_ascii=False, separators=(",", ":"))
            connection.execute(
                """
                INSERT INTO records(
                    app_id, space_id, namespace, collection, record_key,
                    value_json, status, server_seq, created_at, synced_at, deleted_at
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(app_id, space_id, namespace, collection, record_key)
                DO UPDATE SET
                    value_json = excluded.value_json,
                    status = excluded.status,
                    server_seq = excluded.server_seq,
                    synced_at = excluded.synced_at,
                    deleted_at = excluded.deleted_at
                """,
                (
                    app_id, space_id, item.namespace, item.collection, item.key,
                    serialized, item.status, sequence, now, now, deleted_at,
                ),
            )
            saved.append({
                "namespace": item.namespace,
                "collection": item.collection,
                "key": item.key,
                "server_seq": sequence,
            })
        if projector is not None:
            context = RecordProjectionContext(
                connection=connection,
                app_id=app_id,
                space_id=space_id,
                owner_user_id=space["owner_user_id"],
                access_mode=str(space["access_mode"]),
                services=projection_services or {},
            )
            for item in writes:
                projector(context, item)
        return saved

    def needs_sync(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        space_id: str | None,
        cursor: int,
    ) -> bool:
        if cursor < 0:
            raise RecordError("cursor must be non-negative")
        if space_id is None:
            if principal_user_id is None:
                raise AccessDenied("Authentication is required for the default space")
            space_id = self.ensure_private_space(app_id, principal_user_id)

        with self.database.reading() as connection:
            space = self._get_space(connection, app_id, space_id)
            self._authorize(
                space=space,
                principal_user_id=principal_user_id,
                wants_write=False,
            )
            if not self._is_enumerable(space):
                return False
            row = connection.execute(
                """
                SELECT 1
                FROM records
                WHERE app_id = ? AND space_id = ? AND server_seq > ?
                LIMIT 1
                """,
                (app_id, space_id, cursor),
            ).fetchone()
        return row is not None

    def get_record(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        space_id: str,
        namespace: str,
        collection: str,
        key: str,
    ) -> dict[str, Any] | None:
        with self.database.reading() as connection:
            space = self._get_space(connection, app_id, space_id)
            self._authorize(
                space=space,
                principal_user_id=principal_user_id,
                wants_write=False,
            )
            row = connection.execute(
                """
                SELECT value_json, status
                FROM records
                WHERE app_id = ? AND space_id = ? AND namespace = ? AND collection = ? AND record_key = ?
                """,
                (app_id, space_id, namespace, collection, key),
            ).fetchone()
        if row is None or int(row["status"]) == -2:
            return None
        return {"value": json.loads(row["value_json"])}

    def purge_expired_tombstones(self, *, ttl_days: int = 30, now: int | None = None) -> int:
        current_time = int(time.time()) if now is None else now
        cutoff = current_time - ttl_days * 86400
        with self.database.transaction(immediate=True) as connection:
            cursor = connection.execute(
                "DELETE FROM records WHERE status = -2 AND deleted_at < ?",
                (cutoff,),
            )
            return cursor.rowcount

    @staticmethod
    def _allocate_sequences(connection: sqlite3.Connection, count: int) -> int:
        if count == 0:
            row = connection.execute(
                "SELECT current_seq FROM sync_clock WHERE id = 1"
            ).fetchone()
            return int(row["current_seq"]) + 1
        current = int(
            connection.execute(
                "SELECT current_seq FROM sync_clock WHERE id = 1"
            ).fetchone()["current_seq"]
        )
        connection.execute(
            "UPDATE sync_clock SET current_seq = ? WHERE id = 1",
            (current + count,),
        )
        return current + 1

    @staticmethod
    def _get_space(connection: sqlite3.Connection, app_id: str, space_id: str) -> sqlite3.Row:
        row = connection.execute(
            """
            SELECT app_id, id, owner_user_id, access_mode, metadata_json
            FROM spaces WHERE app_id = ? AND id = ?
            """,
            (app_id, space_id),
        ).fetchone()
        if row is None:
            raise SpaceNotFound(f"Unknown space: {app_id}/{space_id}")
        return row

    @staticmethod
    def _authorize(
        *,
        space: sqlite3.Row,
        principal_user_id: int | None,
        wants_write: bool,
    ) -> None:
        authorize_space(
            space=space,
            principal_user_id=principal_user_id,
            wants_write=wants_write,
        )

    @staticmethod
    def _is_enumerable(space: sqlite3.Row) -> bool:
        try:
            metadata = json.loads(space["metadata_json"]) if space["metadata_json"] else {}
        except (TypeError, ValueError):
            metadata = {}
        return bool(metadata.get("_moengine_enumerable", True))

    @staticmethod
    def _validate_writes(writes: tuple[RecordWrite, ...]) -> None:
        for item in writes:
            for label, value in (
                ("namespace", item.namespace),
                ("collection", item.collection),
                ("key", item.key),
            ):
                if not isinstance(value, str) or not value or len(value) > 512:
                    raise RecordError(f"{label} must be a non-empty string up to 512 characters")
            if not isinstance(item.status, int):
                raise RecordError("status must be an integer")
            try:
                json.dumps(item.value, ensure_ascii=False)
            except (TypeError, ValueError) as exc:
                raise RecordError("value must be JSON serializable") from exc

    @staticmethod
    def _row_to_change(row: sqlite3.Row) -> dict[str, Any]:
        return {
            "namespace": row["namespace"],
            "collection": row["collection"],
            "key": row["record_key"],
            "value": json.loads(row["value_json"]) if row["value_json"] is not None else None,
            "status": row["status"],
            "server_seq": row["server_seq"],
            "synced_at": row["synced_at"],
        }
