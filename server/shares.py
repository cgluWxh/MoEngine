from __future__ import annotations

import json
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Iterable, Mapping

from server.db import Database


class ShareError(ValueError):
    pass


class ShareNotFound(ShareError):
    pass


class ShareAccessDenied(ShareError):
    pass


@dataclass(frozen=True, slots=True)
class SharedFile:
    path: Path
    metadata: dict[str, Any]


class ShareStore:
    def __init__(self, database: Database, data_dir: Path) -> None:
        self.database = database
        self.data_dir = data_dir.resolve()

    def replace(
        self,
        *,
        app_id: str,
        owner_user_id: int,
        share_id: str,
        root_key: str,
        records: Iterable[Mapping[str, Any]],
        file_ids: Iterable[str],
        metadata: Mapping[str, Any] | None = None,
    ) -> dict[str, Any]:
        expected_id = f"{owner_user_id}-{root_key}"
        if share_id != expected_id:
            raise ShareError("share_id must be '<owner user id>-<root key>'")
        if not root_key or len(root_key) > 512 or len(share_id) > 1024:
            raise ShareError("Invalid share id or root key")

        values = tuple(records)
        if not values:
            raise ShareError("A share must contain at least one record")
        serialized: list[tuple[str, str, int]] = []
        seen: set[str] = set()
        legacy_paths: set[str] = set()
        for order, value in enumerate(values):
            if not isinstance(value, Mapping):
                raise ShareError("Each shared record must be an object")
            key = value.get("ky")
            if not isinstance(key, str) or not key or len(key) > 512:
                raise ShareError("Each shared record must have a valid ky")
            if key in seen:
                raise ShareError(f"Duplicate shared record: {key}")
            seen.add(key)
            self._collect_legacy_paths(value, legacy_paths)
            try:
                encoded = json.dumps(value, ensure_ascii=False, separators=(",", ":"))
            except (TypeError, ValueError) as exc:
                raise ShareError("Shared records must be JSON serializable") from exc
            serialized.append((key, encoded, order))
        if root_key not in seen:
            raise ShareError("The root record is missing from the share")

        explicit_file_ids = tuple(dict.fromkeys(str(value) for value in file_ids if value))
        now = int(time.time())
        metadata_json = json.dumps(
            dict(metadata or {}), ensure_ascii=False, separators=(",", ":")
        )
        with self.database.transaction(immediate=True) as connection:
            if explicit_file_ids:
                placeholders = ",".join("?" for _ in explicit_file_ids)
                rows = connection.execute(
                    f"""
                    SELECT id FROM files
                    WHERE created_by_app_id = ? AND owner_user_id = ?
                      AND status != -2 AND id IN ({placeholders})
                    """,
                    (app_id, owner_user_id, *explicit_file_ids),
                ).fetchall()
                found = {str(row["id"]) for row in rows}
                missing = [file_id for file_id in explicit_file_ids if file_id not in found]
                if missing:
                    raise ShareError(f"Unknown or inaccessible shared file: {missing[0]}")
            else:
                found = set()
            if legacy_paths:
                placeholders = ",".join("?" for _ in legacy_paths)
                rows = connection.execute(
                    f"""
                    SELECT id FROM files
                    WHERE created_by_app_id = ? AND owner_user_id = ?
                      AND status != -2 AND legacy_path IN ({placeholders})
                    """,
                    (app_id, owner_user_id, *sorted(legacy_paths)),
                ).fetchall()
                found.update(str(row["id"]) for row in rows)
            unique_file_ids = tuple(dict.fromkeys((*explicit_file_ids, *sorted(found))))

            existing = connection.execute(
                "SELECT created_at FROM shares WHERE app_id = ? AND id = ?",
                (app_id, share_id),
            ).fetchone()
            created_at = int(existing["created_at"]) if existing else now
            connection.execute(
                """
                INSERT INTO shares(
                    app_id, id, owner_user_id, root_key, metadata_json,
                    created_at, updated_at
                ) VALUES (?, ?, ?, ?, ?, ?, ?)
                ON CONFLICT(app_id, id) DO UPDATE SET
                    owner_user_id = excluded.owner_user_id,
                    root_key = excluded.root_key,
                    metadata_json = excluded.metadata_json,
                    updated_at = excluded.updated_at
                """,
                (
                    app_id, share_id, owner_user_id, root_key, metadata_json,
                    created_at, now,
                ),
            )
            connection.execute(
                "DELETE FROM share_records WHERE app_id = ? AND share_id = ?",
                (app_id, share_id),
            )
            connection.executemany(
                """
                INSERT INTO share_records(
                    app_id, share_id, record_key, value_json, sort_order
                ) VALUES (?, ?, ?, ?, ?)
                """,
                ((app_id, share_id, key, value, order) for key, value, order in serialized),
            )
            connection.execute(
                "DELETE FROM share_files WHERE app_id = ? AND share_id = ?",
                (app_id, share_id),
            )
            connection.executemany(
                """
                INSERT INTO share_files(app_id, share_id, file_id, created_at)
                VALUES (?, ?, ?, ?)
                """,
                ((app_id, share_id, file_id, now) for file_id in unique_file_ids),
            )
            connection.execute(
                """
                DELETE FROM spaces
                WHERE app_id = ? AND public_key = ? AND owner_user_id = ?
                  AND access_mode = 'public_read'
                """,
                (app_id, share_id, owner_user_id),
            )
        return self.get(app_id=app_id, share_id=share_id)

    def get(self, *, app_id: str, share_id: str) -> dict[str, Any]:
        with self.database.reading() as connection:
            share = connection.execute(
                "SELECT * FROM shares WHERE app_id = ? AND id = ?",
                (app_id, share_id),
            ).fetchone()
            if share is None:
                return self._get_legacy(connection, app_id=app_id, share_id=share_id)
            rows = connection.execute(
                """
                SELECT value_json FROM share_records
                WHERE app_id = ? AND share_id = ?
                ORDER BY sort_order
                """,
                (app_id, share_id),
            ).fetchall()
            file_rows = connection.execute(
                """
                SELECT file_id FROM share_files
                WHERE app_id = ? AND share_id = ? ORDER BY file_id
                """,
                (app_id, share_id),
            ).fetchall()
            return {
                "id": share["id"],
                "owner_user_id": share["owner_user_id"],
                "root_key": share["root_key"],
                "metadata": json.loads(share["metadata_json"]),
                "created_at": share["created_at"],
                "updated_at": share["updated_at"],
                "records": [json.loads(row["value_json"]) for row in rows],
                "file_ids": [row["file_id"] for row in file_rows],
            }

    def delete(self, *, app_id: str, owner_user_id: int, share_id: str) -> None:
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                "SELECT owner_user_id FROM shares WHERE app_id = ? AND id = ?",
                (app_id, share_id),
            ).fetchone()
            if row is None:
                row = connection.execute(
                    """
                    SELECT owner_user_id FROM spaces
                    WHERE app_id = ? AND public_key = ? AND access_mode = 'public_read'
                    """,
                    (app_id, share_id),
                ).fetchone()
                if row is None:
                    raise ShareNotFound(f"Unknown share: {share_id}")
            if int(row["owner_user_id"]) != owner_user_id:
                raise ShareAccessDenied("Only the share owner may delete it")
            connection.execute(
                "DELETE FROM shares WHERE app_id = ? AND id = ?",
                (app_id, share_id),
            )
            connection.execute(
                """
                DELETE FROM spaces
                WHERE app_id = ? AND public_key = ? AND access_mode = 'public_read'
                """,
                (app_id, share_id),
            )

    def file(self, *, app_id: str, share_id: str, file_id: str) -> SharedFile:
        with self.database.reading() as connection:
            row = connection.execute(
                """
                SELECT f.* FROM share_files sf
                JOIN files f ON f.id = sf.file_id
                WHERE sf.app_id = ? AND sf.share_id = ? AND sf.file_id = ?
                  AND f.created_by_app_id = ? AND f.status != -2
                """,
                (app_id, share_id, file_id, app_id),
            ).fetchone()
            if row is None:
                raise ShareNotFound(f"File is not available from share: {file_id}")
            return self._shared_file(row)

    def file_by_legacy_path(
        self, *, app_id: str, share_id: str, legacy_path: str
    ) -> SharedFile:
        normalized = legacy_path.lstrip("/")
        if normalized.startswith("v2/"):
            normalized = normalized[3:]
        with self.database.reading() as connection:
            row = connection.execute(
                """
                SELECT f.* FROM share_files sf
                JOIN files f ON f.id = sf.file_id
                WHERE sf.app_id = ? AND sf.share_id = ?
                  AND f.created_by_app_id = ? AND f.legacy_path = ?
                  AND f.status != -2
                """,
                (app_id, share_id, app_id, normalized),
            ).fetchone()
            if row is None:
                raise ShareNotFound(f"File is not available from share: {legacy_path}")
            return self._shared_file(row)

    def _shared_file(self, row: Any) -> SharedFile:
        item = {
            "id": row["id"],
            "original_name": row["original_name"],
            "mime_type": row["mime_type"],
            "size_bytes": row["size_bytes"],
            "content_hash": row["content_hash"],
        }
        path = (self.data_dir / row["storage_key"]).resolve()
        if self.data_dir not in path.parents or not path.is_file():
            raise ShareNotFound(f"Shared file content is missing: {row['id']}")
        return SharedFile(path=path, metadata=item)

    @staticmethod
    def _get_legacy(connection: Any, *, app_id: str, share_id: str) -> dict[str, Any]:
        space = connection.execute(
            """
            SELECT * FROM spaces
            WHERE app_id = ? AND public_key = ? AND access_mode = 'public_read'
            """,
            (app_id, share_id),
        ).fetchone()
        if space is None:
            raise ShareNotFound(f"Unknown share: {share_id}")
        metadata = json.loads(space["metadata_json"])
        rows = connection.execute(
            """
            SELECT value_json FROM records
            WHERE app_id = ? AND space_id = ? AND collection = 'node'
              AND status != -2
            ORDER BY synced_at, record_key
            """,
            (app_id, space["id"]),
        ).fetchall()
        return {
            "id": share_id,
            "owner_user_id": space["owner_user_id"],
            "root_key": metadata.get("root_record_key", ""),
            "metadata": metadata,
            "created_at": space["created_at"],
            "updated_at": space["updated_at"],
            "records": [json.loads(row["value_json"]) for row in rows],
            "file_ids": [],
        }

    @classmethod
    def _collect_legacy_paths(cls, value: Any, result: set[str]) -> None:
        if isinstance(value, list):
            for child in value:
                cls._collect_legacy_paths(child, result)
            return
        if not isinstance(value, Mapping):
            return
        for key, child in value.items():
            if key in {"path", "src"} and isinstance(child, str):
                normalized = child.lstrip("/")
                if normalized.startswith("v2/"):
                    normalized = normalized[3:]
                if normalized and not normalized.startswith(
                    ("http://", "https://", "blob:", "data:", "//")
                ):
                    result.add(normalized)
            else:
                cls._collect_legacy_paths(child, result)
