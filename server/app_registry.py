from __future__ import annotations

from importlib import import_module
from pathlib import Path

from server.app_base import AppRegistry, Application
from server.console import app as console_app


def _discover_apps() -> list[Application]:
    apps_dir = Path(__file__).resolve().parent.parent / "apps"
    if not apps_dir.is_dir():
        return []
    discovered: list[Application] = []
    for entry in sorted(p for p in apps_dir.iterdir() if p.is_dir()):
        if entry.name.startswith("_") or entry.name.startswith("."):
            continue
        if not (entry / "app.py").is_file():
            continue
        module = import_module(f"apps.{entry.name}")
        app = getattr(module, "app", None)
        if isinstance(app, Application):
            discovered.append(app)
    return discovered


def build_registry(platform_hostname: str) -> AppRegistry:
    registry = AppRegistry(platform_hostname=platform_hostname)
    registry.register(console_app)
    for app in _discover_apps():
        registry.register(app)
    return registry


__all__ = ["build_registry"]
