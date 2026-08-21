from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path


@dataclass(frozen=True, slots=True)
class EngineConfig:
    data_dir: Path
    database_name: str = "engine.db"
    token_ttl_days: int = 365
    authorization_code_ttl_seconds: int = 120
    sso_secret_key: str | None = None
    sso_cookie_secure: bool = False
    sync_batch_size: int = 800
    sync_max_batch_size: int = 1000
    tombstone_ttl_days: int = 30

    @property
    def database_path(self) -> Path:
        return self.data_dir / self.database_name

    @classmethod
    def for_data_dir(cls, data_dir: str | Path) -> "EngineConfig":
        return cls(data_dir=Path(data_dir).resolve())
