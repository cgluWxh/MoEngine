from __future__ import annotations

import hashlib
import secrets
import time
from typing import Any, Iterable


def key_hash(access_key: str) -> str:
    return hashlib.sha256(access_key.encode("utf-8")).hexdigest()


class AccessGrantStore:
    """Additive bearer-key exceptions to normal resource ACLs."""

    def replace_rules(
        self,
        connection: Any,
        *,
        app_id: str,
        owner_user_id: int,
        access_key: str,
        purpose: str,
        rules: Iterable[tuple[str, str, str]],
    ) -> str:
        now = int(time.time())
        digest = key_hash(access_key)
        row = connection.execute(
            "SELECT id FROM access_grants WHERE app_id=? AND key_hash=?",
            (app_id, digest),
        ).fetchone()
        grant_id = str(row["id"]) if row else f"mg_{secrets.token_urlsafe(18)}"
        connection.execute(
            """
            INSERT INTO access_grants(
                id, app_id, owner_user_id, key_hash, purpose,
                expires_at, revoked_at, created_at, updated_at
            ) VALUES (?, ?, ?, ?, ?, NULL, NULL, ?, ?)
            ON CONFLICT(app_id, key_hash) DO UPDATE SET
                owner_user_id=excluded.owner_user_id,
                purpose=excluded.purpose,
                expires_at=NULL,
                revoked_at=NULL,
                updated_at=excluded.updated_at
            """,
            (grant_id, app_id, owner_user_id, digest, purpose, now, now),
        )
        connection.execute(
            "DELETE FROM access_grant_rules WHERE grant_id=?", (grant_id,)
        )
        connection.executemany(
            """
            INSERT INTO access_grant_rules(
                grant_id, resource_type, resource_id, permission
            ) VALUES (?, ?, ?, ?)
            """,
            ((grant_id, resource_type, resource_id, permission)
             for resource_type, resource_id, permission in rules),
        )
        return grant_id

    def delete(self, connection: Any, *, app_id: str, access_key: str) -> None:
        connection.execute(
            "DELETE FROM access_grants WHERE app_id=? AND key_hash=?",
            (app_id, key_hash(access_key)),
        )

    def allows(
        self,
        connection: Any,
        *,
        app_id: str,
        access_key: str,
        resource_type: str,
        resource_id: str,
        permission: str = "read",
    ) -> bool:
        if not access_key:
            return False
        now = int(time.time())
        row = connection.execute(
            """
            SELECT 1 FROM access_grants g
            JOIN access_grant_rules r ON r.grant_id=g.id
            WHERE g.app_id=? AND g.key_hash=? AND g.revoked_at IS NULL
              AND (g.expires_at IS NULL OR g.expires_at>?)
              AND r.resource_type=? AND r.resource_id=? AND r.permission=?
            """,
            (app_id, key_hash(access_key), now, resource_type, resource_id, permission),
        ).fetchone()
        return row is not None
