from __future__ import annotations

from dataclasses import dataclass, field
import json
from pathlib import Path
from typing import Any, Mapping
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError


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
    config_path: Path | None = None
    channel_config: Mapping[str, Any] = field(default_factory=dict)
    scheduler_poll_seconds: float = 1.0
    delivery_worker_count: int = 2

    @property
    def database_path(self) -> Path:
        return self.data_dir / self.database_name

    def timezone_for_user(self, user_id: int | None) -> ZoneInfo:
        default_name = str(self.channel_config.get("default_timezone", "UTC"))
        configured = self.channel_config.get("user_timezones", {})
        timezone_name = default_name
        if isinstance(configured, Mapping) and user_id is not None:
            timezone_name = str(configured.get(str(user_id), default_name))
        try:
            return ZoneInfo(timezone_name)
        except ZoneInfoNotFoundError:
            try:
                return ZoneInfo(default_name)
            except ZoneInfoNotFoundError:
                return ZoneInfo("UTC")

    @classmethod
    def for_data_dir(cls, data_dir: str | Path) -> "EngineConfig":
        resolved = Path(data_dir).resolve()
        config_path = resolved.parent / "config.json"
        values: dict[str, Any] = {}
        if config_path.is_file():
            loaded = json.loads(config_path.read_text(encoding="utf-8"))
            if not isinstance(loaded, dict):
                raise ValueError("MoEngine config.json must contain a JSON object")
            values = loaded
        return cls(
            data_dir=resolved,
            config_path=config_path,
            channel_config=values,
        )
