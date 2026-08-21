from __future__ import annotations

import hashlib
import json
import mimetypes
import os
import secrets
import time
import logging
from dataclasses import dataclass
from pathlib import Path, PurePosixPath
from typing import Any, BinaryIO

from werkzeug.datastructures import FileStorage

from server.db import Database
from server.file_metadata import inspect_file
from server.records import AccessDenied, RecordStore, SpaceNotFound


class FileError(ValueError):
    pass


class FileNotFound(FileError):
    pass


@dataclass(frozen=True, slots=True)
class FilePage:
    files: tuple[dict[str, Any], ...]
    next_cursor: str | None
    has_more: bool


class FileStore:
    def __init__(self, database: Database, data_dir: Path, records: RecordStore) -> None:
        self.database = database
        self.data_dir = data_dir.resolve()
        self.records = records
        self.object_root = self.data_dir / "objects"

    def upload(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        space_id: str | None,
        upload: FileStorage,
        metadata: dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        if principal_user_id is None:
            raise AccessDenied("Authentication is required to upload files")
        if space_id is None:
            space_id = self.records.ensure_private_space(app_id, principal_user_id)
        with self.database.reading() as connection:
            space = self.records._get_space(connection, app_id, space_id)
            self.records._authorize(
                space=space, principal_user_id=principal_user_id, wants_write=True
            )
            owner_user_id = space["owner_user_id"]
        if owner_user_id is None:
            owner_user_id = principal_user_id

        original_name = Path(upload.filename or "file").name or "file"
        extension = Path(original_name).suffix.lower().removeprefix(".")
        file_id = f"mf_{secrets.token_urlsafe(18)}"
        reference_key = PurePosixPath(
            "references", str(owner_user_id), file_id[3:5], file_id
        ).as_posix()
        temporary_root = self.object_root / str(owner_user_id) / ".incoming"
        temporary_root.mkdir(parents=True, exist_ok=True)
        temporary = temporary_root / f".{file_id}.{secrets.token_hex(6)}.tmp"
        created_object_path: Path | None = None
        try:
            size, digest = self._write_upload(upload.stream, temporary)
            inspected = inspect_file(
                temporary,
                data_root=self.data_dir,
                owner_user_id=int(owner_user_id),
                legacy_info={
                    "name": original_name,
                    "type": upload.mimetype
                    or mimetypes.guess_type(original_name)[0]
                    or "application/octet-stream",
                },
            )
            now = int(time.time())
            metadata_json = json.dumps(
                {**inspected.metadata, **(metadata or {})},
                ensure_ascii=False,
                separators=(",", ":"),
                default=str,
            )
            with self.database.transaction(immediate=True) as connection:
                object_row = connection.execute(
                    """
                    SELECT id, storage_key FROM file_objects
                    WHERE owner_user_id = ? AND storage_backend = 'local'
                      AND hash_algorithm = 'sha256' AND content_hash = ?
                    """,
                    (owner_user_id, digest),
                ).fetchone()
                if object_row is None:
                    object_id = f"fo_{secrets.token_urlsafe(18)}"
                    object_key = PurePosixPath(
                        "objects", str(owner_user_id), digest[:2], digest
                    ).as_posix()
                    object_path = self.data_dir / object_key
                    object_path.parent.mkdir(parents=True, exist_ok=True)
                    os.replace(temporary, object_path)
                    created_object_path = object_path
                    connection.execute(
                        """
                        INSERT INTO file_objects(
                            id, owner_user_id, storage_backend, storage_key,
                            hash_algorithm, content_hash, size_bytes, created_at
                        ) VALUES (?, ?, 'local', ?, 'sha256', ?, ?, ?)
                        """,
                        (object_id, owner_user_id, object_key, digest, size, now),
                    )
                else:
                    object_id = str(object_row["id"])
                    object_path = (self.data_dir / object_row["storage_key"]).resolve()
                    if self.data_dir not in object_path.parents or not object_path.is_file():
                        raise FileError(f"Deduplicated file object is missing: {object_id}")
                    temporary.unlink(missing_ok=True)
                connection.execute(
                    """
                    INSERT INTO files(
                        id, created_by_app_id, owner_user_id, uploaded_by_user_id,
                        space_id, storage_backend, storage_key, legacy_path,
                        original_name, extension, mime_type, size_bytes,
                        hash_algorithm, content_hash, width, height,
                        created_at, modified_at, source_created_at, source_modified_at,
                        imported_at, metadata_json, status, deleted_at, object_id
                    ) VALUES (?, ?, ?, ?, ?, 'local', ?, NULL, ?, ?, ?, ?,
                              'sha256', ?, ?, ?, ?, ?, ?, ?, NULL, ?, 0, NULL, ?)
                    """,
                    (
                        file_id, app_id, owner_user_id, principal_user_id, space_id,
                        reference_key, original_name, extension, inspected.mime_type,
                        size, digest, inspected.width, inspected.height, now,
                        inspected.modified_at, inspected.source_created_at,
                        inspected.source_modified_at, metadata_json, object_id,
                    ),
                )
            return self.get(
                app_id=app_id,
                principal_user_id=principal_user_id,
                file_id=file_id,
                wants_write=False,
            )
        except Exception:
            temporary.unlink(missing_ok=True)
            if created_object_path is not None:
                created_object_path.unlink(missing_ok=True)
            raise

    def list(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        space_id: str | None,
        limit: int,
        cursor: str | None,
        mime_prefix: str | None,
    ) -> FilePage:
        if limit < 1 or limit > 500:
            raise FileError("limit must be between 1 and 500")
        if space_id is None:
            if principal_user_id is None:
                raise AccessDenied("Authentication is required for the default space")
            space_id = self.records.ensure_private_space(app_id, principal_user_id)
        with self.database.reading() as connection:
            space = self.records._get_space(connection, app_id, space_id)
            self.records._authorize(
                space=space, principal_user_id=principal_user_id, wants_write=False
            )
            clauses = ["created_by_app_id = ?", "space_id = ?", "status != -2"]
            values: list[Any] = [app_id, space_id]
            if cursor:
                clauses.append("id < ?")
                values.append(cursor)
            if mime_prefix:
                clauses.append("mime_type LIKE ?")
                values.append(f"{mime_prefix}%")
            values.append(limit + 1)
            rows = connection.execute(
                f"""
                SELECT * FROM files WHERE {' AND '.join(clauses)}
                ORDER BY id DESC LIMIT ?
                """,
                values,
            ).fetchall()
        has_more = len(rows) > limit
        page = rows[:limit]
        return FilePage(
            files=tuple(self._serialize(row) for row in page),
            next_cursor=page[-1]["id"] if has_more and page else None,
            has_more=has_more,
        )

    def get(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        file_id: str,
        wants_write: bool,
    ) -> dict[str, Any]:
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT * FROM files WHERE id = ? AND created_by_app_id = ?",
                (file_id, app_id),
            ).fetchone()
            if row is None or row["status"] == -2:
                raise FileNotFound(f"Unknown file: {file_id}")
            space = self.records._get_space(connection, app_id, row["space_id"])
            self.records._authorize(
                space=space,
                principal_user_id=principal_user_id,
                wants_write=wants_write,
            )
            return self._serialize(row)

    def resolve_legacy_path(
        self, *, app_id: str, principal_user_id: int | None, legacy_path: str
    ) -> dict[str, Any]:
        normalized = legacy_path.lstrip("/")
        if normalized.startswith("v2/"):
            normalized = normalized[3:]
        with self.database.reading() as connection:
            row = connection.execute(
                """
                SELECT * FROM files
                WHERE created_by_app_id = ? AND legacy_path = ? AND status != -2
                """,
                (app_id, normalized),
            ).fetchone()
            if row is None:
                raise FileNotFound(f"Unknown legacy file: {legacy_path}")
            space = self.records._get_space(connection, app_id, row["space_id"])
            self.records._authorize(
                space=space, principal_user_id=principal_user_id, wants_write=False
            )
            return self._serialize(row)

    def content_path(
        self, *, app_id: str, principal_user_id: int | None, file_id: str
    ) -> tuple[Path, dict[str, Any]]:
        item = self.get(
            app_id=app_id,
            principal_user_id=principal_user_id,
            file_id=file_id,
            wants_write=False,
        )
        with self.database.reading() as connection:
            file_row = connection.execute(
                "SELECT object_id FROM files WHERE id=?", (file_id,)
            ).fetchone()
            object_row = connection.execute(
                "SELECT storage_key FROM file_objects WHERE id = ?",
                (file_row["object_id"],),
            ).fetchone() if file_row is not None and file_row["object_id"] else None
        storage_key = object_row["storage_key"] if object_row is not None else item["storage_key"]
        path = (self.data_dir / storage_key).resolve()
        if self.data_dir not in path.parents or not path.is_file():
            raise FileNotFound(f"File content is missing: {file_id}")
        return path, item

    def delete(
        self, *, app_id: str, principal_user_id: int | None, file_id: str
    ) -> None:
        self.get(
            app_id=app_id,
            principal_user_id=principal_user_id,
            file_id=file_id,
            wants_write=True,
        )
        with self.database.transaction() as connection:
            connection.execute(
                "UPDATE files SET status = -2, deleted_at = ? WHERE id = ?",
                (int(time.time()), file_id),
            )

    def purge_expired_tombstones(
        self, *, ttl_days: int = 30, now: int | None = None
    ) -> int:
        current_time = int(time.time()) if now is None else now
        cutoff = current_time - ttl_days * 86400
        purged = 0
        with self.database.reading() as connection:
            rows = connection.execute(
                """
                SELECT id, object_id, storage_key FROM files
                WHERE status = -2 AND deleted_at < ? ORDER BY deleted_at, id
                """,
                (cutoff,),
            ).fetchall()
        for row in rows:
            try:
                if row["object_id"] is None:
                    path = (self.data_dir / row["storage_key"]).resolve()
                    if self.data_dir not in path.parents:
                        raise FileError(f"File path escapes data directory: {row['id']}")
                    path.unlink(missing_ok=True)
                with self.database.transaction(immediate=True) as connection:
                    current = connection.execute(
                        "SELECT object_id FROM files WHERE id=? AND status=-2 AND deleted_at < ?",
                        (row["id"], cutoff),
                    ).fetchone()
                    if current is None:
                        continue
                    object_id = current["object_id"]
                    if object_id is not None:
                        references = connection.execute(
                            "SELECT count(*) AS count FROM files WHERE object_id=? AND id!=?",
                            (object_id, row["id"]),
                        ).fetchone()["count"]
                        if references == 0:
                            object_row = connection.execute(
                                "SELECT storage_key FROM file_objects WHERE id=?",
                                (object_id,),
                            ).fetchone()
                            if object_row is not None:
                                object_path = (self.data_dir / object_row["storage_key"]).resolve()
                                if self.data_dir not in object_path.parents:
                                    raise FileError(f"File object path escapes data directory: {object_id}")
                                object_path.unlink(missing_ok=True)
                    connection.execute("DELETE FROM files WHERE id=?", (row["id"],))
                    if object_id is not None and references == 0:
                        connection.execute("DELETE FROM file_objects WHERE id=?", (object_id,))
                    purged += 1
            except (OSError, FileError):
                logging.exception("Failed to purge file tombstone %s", row["id"])
        return purged

    @staticmethod
    def _write_upload(source: BinaryIO, target: Path) -> tuple[int, str]:
        digest = hashlib.sha256()
        size = 0
        with target.open("xb") as handle:
            while chunk := source.read(1024 * 1024):
                handle.write(chunk)
                digest.update(chunk)
                size += len(chunk)
        return size, digest.hexdigest()

    @staticmethod
    def _serialize(row: Any) -> dict[str, Any]:
        return {
            "id": row["id"],
            "app_id": row["created_by_app_id"],
            "owner_user_id": row["owner_user_id"],
            "uploaded_by_user_id": row["uploaded_by_user_id"],
            "space_id": row["space_id"],
            "storage_key": row["storage_key"],
            "legacy_path": row["legacy_path"],
            "original_name": row["original_name"],
            "extension": row["extension"] or "",
            "mime_type": row["mime_type"],
            "size_bytes": row["size_bytes"],
            "hash_algorithm": row["hash_algorithm"],
            "content_hash": row["content_hash"],
            "width": row["width"],
            "height": row["height"],
            "created_at": row["created_at"],
            "modified_at": row["modified_at"],
            "source_created_at": row["source_created_at"],
            "source_modified_at": row["source_modified_at"],
            "metadata": json.loads(row["metadata_json"]),
            "status": row["status"],
        }
