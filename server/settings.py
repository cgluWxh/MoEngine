from __future__ import annotations

import time
from typing import Any
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from server.db import Database


class SettingError(ValueError):
    pass


class UserSettingsStore:
    def __init__(self, database: Database, *, default_timezone: str = "UTC") -> None:
        self.database = database
        self.default_timezone = default_timezone

    def get_timezone(self, user_id: int) -> ZoneInfo:
        return ZoneInfo(self.get_timezone_name(user_id))

    def timezone_for_user(self, user_id: int) -> ZoneInfo:
        return self.get_timezone(user_id)

    def get_timezone_name(self, user_id: int) -> str:
        name = self.default_timezone
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT timezone FROM user_settings WHERE user_id = ?", (user_id,)
            ).fetchone()
            if row is not None and row["timezone"]:
                name = row["timezone"]
        try:
            ZoneInfo(name)
        except ZoneInfoNotFoundError:
            try:
                ZoneInfo(self.default_timezone)
            except ZoneInfoNotFoundError:
                name = "UTC"
        return name

    def set_timezone(self, user_id: int, timezone: str) -> None:
        name = timezone.strip()
        if not name or len(name) > 64:
            raise SettingError("timezone must be between 1 and 64 characters")
        try:
            ZoneInfo(name)
        except ZoneInfoNotFoundError as exc:
            raise SettingError(f"Unknown timezone: {name}") from exc
        now = int(time.time())
        with self.database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO user_settings(user_id, timezone, updated_at)
                VALUES (?, ?, ?)
                ON CONFLICT(user_id) DO UPDATE SET
                    timezone = excluded.timezone, updated_at = excluded.updated_at
                """,
                (user_id, name, now),
            )

    @staticmethod
    def _user_setting(row: Any) -> dict[str, Any]:
        return {"timezone": row["timezone"], "updated_at": row["updated_at"]}
