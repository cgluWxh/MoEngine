"""通过 core 的内部接口了解已安装的 App，并把 inbound 消息交给 App 后端。"""
from __future__ import annotations

import json
import threading
import time
from dataclasses import dataclass
from typing import Any, Mapping

import requests


class InboundError(RuntimeError):
    pass


@dataclass(frozen=True, slots=True)
class InboundDeclaration:
    """moe.yaml 里的一条 inbound：prefix 路由或 fallback，到点 POST 到 path。"""

    app_id: str
    prefix: str | None
    path: str
    is_fallback: bool


class Apps:
    """core 上已安装 App 的缓存视图（10 秒刷新一次）。"""

    CACHE_SECONDS = 10.0

    def __init__(self, internal_url: str, token: str, timeout: float = 30.0) -> None:
        self.internal_url = internal_url.rstrip("/")
        self.token = token
        self.timeout = timeout
        self._lock = threading.Lock()
        self._apps: list[Mapping[str, Any]] = []
        self._loaded_at = 0.0

    def _headers(self) -> dict[str, str]:
        return {"Authorization": f"Bearer {self.token}"}

    def _list(self) -> list[Mapping[str, Any]]:
        with self._lock:
            if time.monotonic() - self._loaded_at < self.CACHE_SECONDS:
                return self._apps
        response = requests.get(f"{self.internal_url}/v1/services/apps", headers=self._headers(), timeout=10)
        response.raise_for_status()
        apps = list(response.json().get("apps") or [])
        with self._lock:
            self._apps, self._loaded_at = apps, time.monotonic()
        return apps

    def ids(self) -> list[str]:
        return [str(app["id"]) for app in self._list()]

    def display_name(self, app_id: str) -> str:
        for app in self._list():
            if app["id"] == app_id:
                return str(app.get("name") or app_id)
        return app_id

    def inbound_declarations(self) -> list[InboundDeclaration]:
        declarations = []
        for app in self._list():
            for item in app.get("inbound") or []:
                declarations.append(InboundDeclaration(
                    app_id=str(app["id"]),
                    prefix=item.get("prefix") or None,
                    path=str(item["path"]),
                    is_fallback=bool(item.get("fallback")),
                ))
        return declarations

    def inbound_paths(self, app_id: str) -> set[str]:
        return {d.path for d in self.inbound_declarations() if d.app_id == app_id}

    def invoke_inbound(
        self, *, app_id: str, path: str, user_id: int, message: Mapping[str, Any]
    ) -> str | None:
        """POST 到 App 的 inbound path。回复：JSON 的 reply 字段，或 text/plain 的正文；其他视为不回复。"""
        response = requests.post(
            f"{self.internal_url}/v1/services/apps/{app_id}/inbound",
            params={"path": path, "user_id": str(user_id)},
            data=json.dumps(dict(message), ensure_ascii=False).encode("utf-8"),
            headers={**self._headers(), "Content-Type": "application/json"},
            timeout=self.timeout,
        )
        if response.status_code >= 300:
            raise InboundError(f"{app_id}{path} returned {response.status_code}: {response.text[:300]}")
        content_type = response.headers.get("Content-Type", "")
        if content_type.startswith("application/json"):
            try:
                payload = response.json()
            except ValueError:
                return None
            reply = payload.get("reply") if isinstance(payload, dict) else None
            return reply if isinstance(reply, str) and reply else None
        if content_type.startswith("text/plain"):
            return response.text or None
        return None
