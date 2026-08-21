from __future__ import annotations

import tempfile
import time
from pathlib import Path

from server.auth import import_user, legacy_password_hash
from server.db import Database


class TemporaryDatabase:
    def __init__(self) -> None:
        self._temporary_directory = tempfile.TemporaryDirectory()
        self.path = Path(self._temporary_directory.name) / "engine.db"
        self.database = Database(self.path)
        self.database.initialize()

    def add_user(
        self,
        *,
        user_id: int = 1,
        username: str = "alice",
        password: str = "secret",
    ) -> None:
        with self.database.transaction() as connection:
            import_user(
                connection,
                user_id=user_id,
                username=username,
                password_hash=legacy_password_hash(password),
                created_at=int(time.time()),
            )

    def close(self) -> None:
        self._temporary_directory.cleanup()

