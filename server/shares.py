from __future__ import annotations

import json
import time
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Iterable, Mapping

from server.db import Database
from server.grants import AccessGrantStore, key_hash


class ShareError(ValueError): pass
class ShareNotFound(ShareError): pass
class ShareAccessDenied(ShareError): pass


@dataclass(frozen=True, slots=True)
class SharedFile:
    path: Path
    metadata: dict[str, Any]


class ShareStore:
    """NoteKit full-replacement publishing over generic spaces, records and grants."""

    def __init__(self, database: Database, data_dir: Path, grants: AccessGrantStore) -> None:
        self.database = database
        self.data_dir = data_dir.resolve()
        self.grants = grants

    @staticmethod
    def space_id(share_id: str) -> str:
        return f"share:{share_id}"

    def replace(self, *, app_id: str, owner_user_id: int, share_id: str,
                root_key: str, records: Iterable[Mapping[str, Any]],
                file_ids: Iterable[str], metadata: Mapping[str, Any] | None = None) -> dict[str, Any]:
        if share_id != f"{owner_user_id}-{root_key}":
            raise ShareError("share_id must be '<owner user id>-<root key>'")
        if not root_key or len(root_key) > 512 or len(share_id) > 1024:
            raise ShareError("Invalid share id or root key")
        values = tuple(records)
        if not values:
            raise ShareError("A share must contain at least one record")
        encoded: list[tuple[str, str, int]] = []
        seen: set[str] = set()
        paths: set[str] = set()
        referenced_ids = {str(value) for value in file_ids if value}
        for value in values:
            if not isinstance(value, Mapping):
                raise ShareError("Each shared record must be an object")
            record_key = value.get("ky")
            if not isinstance(record_key, str) or not record_key or len(record_key) > 512:
                raise ShareError("Each shared record must have a valid ky")
            if record_key in seen:
                raise ShareError(f"Duplicate shared record: {record_key}")
            seen.add(record_key)
            self._collect_file_references(value, referenced_ids, paths)
            encoded.append((record_key, json.dumps(value, ensure_ascii=False, separators=(",", ":")), int(value.get("status", 0))))
        if root_key not in seen:
            raise ShareError("The root record is missing from the share")

        now = int(time.time())
        space_id = self.space_id(share_id)
        space_metadata = {
            **dict(metadata or {}),
            "_moengine_kind": "share",
            "root_record_key": root_key,
        }
        with self.database.transaction(immediate=True) as connection:
            allowed_files = self._resolve_files(connection, app_id, owner_user_id, referenced_ids, paths)
            existing = connection.execute(
                "SELECT owner_user_id, created_at FROM spaces WHERE app_id=? AND id=?",
                (app_id, space_id),
            ).fetchone()
            if existing is not None and int(existing["owner_user_id"]) != owner_user_id:
                raise ShareAccessDenied("Only the share owner may replace it")
            created_at = int(existing["created_at"]) if existing else now
            connection.execute(
                """INSERT INTO spaces(app_id,id,owner_user_id,access_mode,public_key,metadata_json,created_at,updated_at)
                   VALUES (?, ?, ?, 'public_read', ?, ?, ?, ?)
                   ON CONFLICT(app_id,id) DO UPDATE SET owner_user_id=excluded.owner_user_id,
                     access_mode='public_read',public_key=excluded.public_key,
                     metadata_json=excluded.metadata_json,updated_at=excluded.updated_at""",
                (app_id, space_id, owner_user_id, share_id,
                 json.dumps(space_metadata, ensure_ascii=False, separators=(",", ":")), created_at, now),
            )
            connection.execute("DELETE FROM records WHERE app_id=? AND space_id=?", (app_id, space_id))
            first_seq = self._allocate_sequences(connection, len(encoded))
            connection.executemany(
                """INSERT INTO records(app_id,space_id,namespace,collection,record_key,value_json,
                     status,server_seq,created_at,synced_at,deleted_at)
                   VALUES (?, ?, 'document', 'node', ?, ?, ?, ?, ?, ?, ?)""",
                ((app_id, space_id, record_key, value, status, first_seq + index,
                  now, now, now if status == -2 else None)
                 for index, (record_key, value, status) in enumerate(encoded)),
            )
            self.grants.replace_rules(
                connection, app_id=app_id, owner_user_id=owner_user_id,
                access_key=share_id, purpose="share",
                rules=(("file", file_id, "read") for file_id in sorted(allowed_files)),
            )
        return self.get(app_id=app_id, share_id=share_id)

    def get(self, *, app_id: str, share_id: str) -> dict[str, Any]:
        with self.database.reading() as connection:
            space = connection.execute(
                "SELECT * FROM spaces WHERE app_id=? AND public_key=? AND access_mode='public_read'",
                (app_id, share_id),
            ).fetchone()
            if space is None:
                raise ShareNotFound(f"Unknown share: {share_id}")
            metadata = json.loads(space["metadata_json"])
            rows = connection.execute(
                """SELECT value_json FROM records WHERE app_id=? AND space_id=?
                   AND collection='node' AND status!=-2 ORDER BY server_seq""",
                (app_id, space["id"]),
            ).fetchall()
            granted = connection.execute(
                """SELECT r.resource_id FROM access_grants g JOIN access_grant_rules r ON r.grant_id=g.id
                   WHERE g.app_id=? AND g.key_hash=? AND g.revoked_at IS NULL
                     AND r.resource_type='file' AND r.permission='read' ORDER BY r.resource_id""",
                (app_id, key_hash(share_id)),
            ).fetchall()
            return {"id": share_id, "space_id": space["id"],
                    "owner_user_id": space["owner_user_id"],
                    "root_key": metadata.get("root_record_key", ""), "metadata": metadata,
                    "created_at": space["created_at"], "updated_at": space["updated_at"],
                    "records": [json.loads(row["value_json"]) for row in rows],
                    "file_ids": [row["resource_id"] for row in granted]}

    def delete(self, *, app_id: str, owner_user_id: int, share_id: str) -> None:
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute("SELECT owner_user_id FROM spaces WHERE app_id=? AND public_key=?", (app_id, share_id)).fetchone()
            if row is None: raise ShareNotFound(f"Unknown share: {share_id}")
            if int(row["owner_user_id"]) != owner_user_id:
                raise ShareAccessDenied("Only the share owner may delete it")
            connection.execute("DELETE FROM spaces WHERE app_id=? AND public_key=?", (app_id, share_id))
            self.grants.delete(connection, app_id=app_id, access_key=share_id)

    def file(self, *, app_id: str, share_id: str, file_id: str) -> SharedFile:
        with self.database.reading() as connection:
            if not self.grants.allows(connection, app_id=app_id, access_key=share_id,
                                      resource_type="file", resource_id=file_id):
                raise ShareNotFound(f"File is not available from share: {file_id}")
            row = connection.execute(
                """SELECT f.*, o.storage_key AS object_storage_key,
                          o.content_hash AS object_content_hash,
                          o.size_bytes AS object_size_bytes
                   FROM files f JOIN file_objects o ON o.id=f.object_id
                   WHERE f.id=? AND f.created_by_app_id=? AND f.status!=-2""",
                (file_id, app_id),
            ).fetchone()
            if row is None: raise ShareNotFound(f"File is not available from share: {file_id}")
            return self._shared_file(row)

    def file_by_legacy_path(self, *, app_id: str, share_id: str, legacy_path: str) -> SharedFile:
        normalized = self._normalize_path(legacy_path)
        with self.database.reading() as connection:
            rows = connection.execute(
                """SELECT f.*, o.storage_key AS object_storage_key,
                          o.content_hash AS object_content_hash,
                          o.size_bytes AS object_size_bytes
                   FROM files f JOIN file_objects o ON o.id=f.object_id
                   WHERE f.created_by_app_id=? AND f.legacy_path=? AND f.status!=-2""",
                (app_id, normalized),
            ).fetchall()
            for row in rows:
                if self.grants.allows(connection, app_id=app_id, access_key=share_id,
                                      resource_type="file", resource_id=str(row["id"])):
                    return self._shared_file(row)
        raise ShareNotFound(f"File is not available from share: {legacy_path}")

    def _resolve_files(self, connection: Any, app_id: str, owner_user_id: int,
                       file_ids: set[str], paths: set[str]) -> set[str]:
        found: set[str] = set()
        if file_ids:
            marks = ",".join("?" for _ in file_ids)
            rows = connection.execute(f"SELECT id FROM files WHERE created_by_app_id=? AND owner_user_id=? AND status!=-2 AND id IN ({marks})", (app_id, owner_user_id, *sorted(file_ids))).fetchall()
            found.update(str(row["id"]) for row in rows)
            missing = file_ids - found
            if missing: raise ShareError(f"Unknown or inaccessible shared file: {sorted(missing)[0]}")
        if paths:
            marks = ",".join("?" for _ in paths)
            rows = connection.execute(f"SELECT id FROM files WHERE created_by_app_id=? AND owner_user_id=? AND status!=-2 AND legacy_path IN ({marks})", (app_id, owner_user_id, *sorted(paths))).fetchall()
            found.update(str(row["id"]) for row in rows)
        return found

    def _shared_file(self, row: Any) -> SharedFile:
        path = (self.data_dir / row["object_storage_key"]).resolve()
        if self.data_dir not in path.parents or not path.is_file():
            raise ShareNotFound(f"Shared file content is missing: {row['id']}")
        return SharedFile(path, {"id": row["id"], "original_name": row["original_name"],
                                 "mime_type": row["mime_type"], "size_bytes": row["object_size_bytes"],
                                 "content_hash": row["object_content_hash"]})

    @classmethod
    def _collect_file_references(cls, value: Any, file_ids: set[str], paths: set[str]) -> None:
        if isinstance(value, list):
            for child in value: cls._collect_file_references(child, file_ids, paths)
        elif isinstance(value, Mapping):
            for key, child in value.items():
                if key == "fileId" and isinstance(child, str) and child: file_ids.add(child)
                elif key in {"path", "src"} and isinstance(child, str):
                    normalized = cls._normalize_path(child)
                    if normalized and not normalized.startswith(("http://", "https://", "blob:", "data:", "//", "__moengine/")): paths.add(normalized)
                else: cls._collect_file_references(child, file_ids, paths)

    @staticmethod
    def _normalize_path(value: str) -> str:
        normalized = value.lstrip("/")
        return normalized[3:] if normalized.startswith("v2/") else normalized

    @staticmethod
    def _allocate_sequences(connection: Any, count: int) -> int:
        current = int(connection.execute("SELECT current_seq FROM sync_clock WHERE id=1").fetchone()["current_seq"])
        connection.execute("UPDATE sync_clock SET current_seq=? WHERE id=1", (current + count,))
        return current + 1
