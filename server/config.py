from __future__ import annotations

from dataclasses import dataclass, field
import json
from pathlib import Path
from typing import Any, Mapping
from urllib.parse import urlsplit

from server.hosts import normalize_hostname, parse_host_claim

DEFAULT_PUBLIC_ORIGIN = "http://app.localhost:4532"


def _parse_public_origin(value: str) -> str:
    origin = value.strip()
    if not origin:
        raise ValueError("public_origin must not be empty")
    parsed = urlsplit(origin)
    if parsed.scheme not in {"http", "https"}:
        raise ValueError("public_origin must include an http or https scheme")
    if parsed.username is not None or parsed.password is not None:
        raise ValueError("public_origin must not contain user info")
    if parsed.path not in ("", "/") or parsed.query or parsed.fragment:
        raise ValueError("public_origin must not contain a path, query or fragment")
    if not parsed.hostname:
        raise ValueError("public_origin must include a hostname")
    if parsed.scheme == "http":
        hostname = normalize_hostname(parsed.hostname)
        if hostname != "localhost" and not hostname.endswith(".localhost"):
            raise ValueError(
                "public_origin with an http scheme is only allowed for localhost/.localhost hosts"
            )
    return origin.rstrip("/")


@dataclass(frozen=True, slots=True)
class EngineConfig:
    data_dir: Path
    public_origin: str = DEFAULT_PUBLIC_ORIGIN
    app_hostname_suffix: str | None = None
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
    admin_user_ids: frozenset[int] = frozenset()

    def __post_init__(self) -> None:
        object.__setattr__(self, "public_origin", _parse_public_origin(self.public_origin))
        suffix = self.app_hostname_suffix
        if suffix is None:
            platform_hostname = self.platform_hostname
            suffix = platform_hostname.removeprefix("app.")
        claim = parse_host_claim(suffix)
        object.__setattr__(self, "app_hostname_suffix", claim.hostname)
        try:
            admin_user_ids = frozenset(self.admin_user_ids)
        except TypeError as exc:
            raise ValueError("admin_user_ids must be an array of positive integers") from exc
        if any(isinstance(value, bool) or not isinstance(value, int) or value < 1 for value in admin_user_ids):
            raise ValueError("admin_user_ids must be an array of positive integers")
        object.__setattr__(self, "admin_user_ids", admin_user_ids)

    @property
    def database_path(self) -> Path:
        return self.data_dir / self.database_name

    @property
    def platform_hostname(self) -> str:
        return normalize_hostname(urlsplit(self.public_origin).hostname or "")

    @property
    def api_base_url(self) -> str:
        return self.public_origin

    @property
    def sso_login_url(self) -> str:
        return f"{self.public_origin}/auth/sso"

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
        channel_config = dict(values)
        public_origin = channel_config.pop("public_origin", None)
        app_hostname_suffix = channel_config.pop("app_hostname_suffix", None)
        admin_user_ids = channel_config.pop("admin_user_ids", [])
        if not isinstance(admin_user_ids, list):
            raise ValueError("admin_user_ids must be an array of positive integers")
        return cls(
            data_dir=resolved,
            config_path=config_path,
            public_origin=str(public_origin) if public_origin else DEFAULT_PUBLIC_ORIGIN,
            app_hostname_suffix=(
                str(app_hostname_suffix) if app_hostname_suffix else None
            ),
            channel_config=channel_config,
            admin_user_ids=frozenset(admin_user_ids),
        )
