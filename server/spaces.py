from __future__ import annotations

import json
import secrets
import time
from dataclasses import dataclass
from typing import Any

from server.db import Database
from server.grants import AccessGrantStore, key_hash
from server.records import authorize_space


class SpaceError(ValueError):
    pass


class SpaceNotFound(SpaceError):
    pass


class OwnedSpaceNotFound(SpaceError):
    pass


@dataclass(frozen=True, slots=True)
class SpacePage:
    spaces: tuple[dict[str, Any], ...]
    next_cursor: str | None
    has_more: bool


class SpaceStore:
    def __init__(self, database: Database, grants: AccessGrantStore) -> None:
        self.database = database
        self.grants = grants

    def list_owned(
        self,
        *,
        app_id: str,
        owner_user_id: int,
        access_mode: str | None,
        kind: str | None,
        query: str | None,
        limit: int,
        cursor: str | None,
    ) -> SpacePage:
        if limit < 1 or limit > 100:
            raise SpaceError("limit must be between 1 and 100")
        if access_mode is not None and access_mode not in {
            "private", "public_read", "public_rw"
        }:
            raise SpaceError("invalid access_mode")
        try:
            offset = int(cursor or "0")
        except ValueError as exc:
            raise SpaceError("invalid cursor") from exc
        if offset < 0:
            raise SpaceError("invalid cursor")

        clauses = ["s.app_id=?", "s.owner_user_id=?"]
        values: list[Any] = [app_id, owner_user_id]
        if access_mode is not None:
            clauses.append("s.access_mode=?")
            values.append(access_mode)
        if kind is not None:
            if not kind or len(kind) > 120:
                raise SpaceError("invalid kind")
            if kind == "share":
                clauses.append(
                    "(json_extract(s.metadata_json, '$._moengine_kind')='share' "
                    "OR (s.access_mode='public_read' AND "
                    "json_extract(s.metadata_json, '$.root_record_key') IS NOT NULL))"
                )
            else:
                clauses.append("json_extract(s.metadata_json, '$._moengine_kind')=?")
                values.append(kind)
        if query is not None:
            query = query.strip()
            if len(query) > 200:
                raise SpaceError("query is too long")
            if query:
                clauses.append("json_extract(s.metadata_json, '$.title') LIKE ? ESCAPE '\\'")
                escaped = query.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")
                values.append(f"%{escaped}%")
        values.extend((limit + 1, offset))
        with self.database.reading() as connection:
            rows = connection.execute(
                f"""
                SELECT s.*,
                    (SELECT COUNT(*) FROM records r
                     WHERE r.app_id=s.app_id AND r.space_id=s.id AND r.status!=-2)
                        AS record_count
                FROM spaces s
                WHERE {' AND '.join(clauses)}
                ORDER BY s.updated_at DESC, s.id DESC
                LIMIT ? OFFSET ?
                """,
                values,
            ).fetchall()
            page_rows = rows[:limit]
            items = tuple(self._serialize(connection, row) for row in page_rows)
        has_more = len(rows) > limit
        return SpacePage(
            spaces=items,
            next_cursor=str(offset + limit) if has_more else None,
            has_more=has_more,
        )

    def get(
        self,
        *,
        app_id: str,
        principal_user_id: int | None,
        space_id: str,
    ) -> dict[str, Any]:
        with self.database.reading() as connection:
            row = connection.execute(
                """
                SELECT s.*,
                    (SELECT COUNT(*) FROM records r
                     WHERE r.app_id=s.app_id AND r.space_id=s.id AND r.status!=-2)
                        AS record_count
                FROM spaces s
                WHERE s.app_id=? AND s.id=?
                """,
                (app_id, space_id),
            ).fetchone()
            if row is None:
                raise SpaceNotFound(f"Unknown space: {app_id}/{space_id}")
            authorize_space(
                space=row,
                principal_user_id=principal_user_id,
                wants_write=False,
            )
            return self._serialize(connection, row)

    def create_anonymous(self, *, app_id: str, kind: str = "paste") -> dict[str, Any]:
        token = secrets.token_urlsafe(32)
        space_id = f"{kind}:{token}"
        now = int(time.time())
        metadata = {"_moengine_enumerable": False, "_moengine_kind": kind}
        with self.database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO spaces(
                    app_id, id, owner_user_id, access_mode, public_key,
                    metadata_json, created_at, updated_at
                ) VALUES (?, ?, NULL, 'public_rw', ?, ?, ?, ?)
                """,
                (
                    app_id, space_id, token,
                    json.dumps(metadata, ensure_ascii=False, separators=(",", ":")),
                    now, now,
                ),
            )
        return self.get(app_id=app_id, principal_user_id=None, space_id=space_id)

    def delete_owned(self, *, app_id: str, owner_user_id: int, space_id: str) -> None:
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                "SELECT public_key FROM spaces WHERE app_id=? AND id=? AND owner_user_id=?",
                (app_id, space_id, owner_user_id),
            ).fetchone()
            if row is None:
                raise OwnedSpaceNotFound(space_id)
            public_key = row["public_key"]
            if public_key:
                self.grants.delete(
                    connection, app_id=app_id, access_key=str(public_key)
                )
            connection.execute(
                "DELETE FROM spaces WHERE app_id=? AND id=?", (app_id, space_id)
            )

    @staticmethod
    def _serialize(connection: Any, row: Any) -> dict[str, Any]:
        file_grant_count = 0
        public_key = row["public_key"]
        if public_key:
            count = connection.execute(
                """
                SELECT COUNT(*) AS count FROM access_grants g
                JOIN access_grant_rules r ON r.grant_id=g.id
                WHERE g.app_id=? AND g.key_hash=? AND g.revoked_at IS NULL
                  AND r.resource_type='file' AND r.permission='read'
                """,
                (row["app_id"], key_hash(str(public_key))),
            ).fetchone()
            file_grant_count = int(count["count"])
        metadata = json.loads(row["metadata_json"]) if row["metadata_json"] else {}
        return {
            "id": row["id"],
            "owner_user_id": row["owner_user_id"],
            "access_mode": row["access_mode"],
            "public_key": public_key,
            "metadata": metadata,
            "enumerable": bool(metadata.get("_moengine_enumerable", True)),
            "record_count": int(row["record_count"]),
            "file_grant_count": file_grant_count,
            "created_at": row["created_at"],
            "updated_at": row["updated_at"],
        }
