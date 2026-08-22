from __future__ import annotations

import tempfile
import time
from pathlib import Path

from server.auth import import_user, legacy_password_hash
from server.db import Database

PLATFORM_BASE_URL = "http://app.localhost:4532"


class HostBoundClient:
    """Wraps a Flask test client so every request uses a fixed platform Host.

    The host dispatcher rejects unregistered hostnames with 421, and Werkzeug's
    test client otherwise defaults to ``localhost``, so tests must pin the
    canonical platform origin as the base URL for every request.
    """

    _METHODS = (
        "open", "get", "post", "put", "patch", "delete", "head", "options", "trace",
    )

    def __init__(self, client, base_url: str = PLATFORM_BASE_URL) -> None:
        self._client = client
        self._base_url = base_url

    def __getattr__(self, name: str):
        attr = getattr(self._client, name)
        if name in self._METHODS:

            def _request(*args, **kwargs):
                kwargs.setdefault("base_url", self._base_url)
                return attr(*args, **kwargs)

            return _request
        return attr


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

