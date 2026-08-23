from __future__ import annotations

import importlib
import logging
import sys
import threading
from dataclasses import dataclass
from pathlib import Path
from types import ModuleType
from typing import Any, Mapping

from server.app_base import AppRegistry, Application
from server.console import app as console_app


def _discover_apps() -> list[tuple[Application, str]]:
    apps_dir = Path(__file__).resolve().parent.parent / "apps"
    if not apps_dir.is_dir():
        return []
    discovered: list[tuple[Application, str]] = []
    for entry in sorted(p for p in apps_dir.iterdir() if p.is_dir()):
        if entry.name.startswith("_") or entry.name.startswith("."):
            continue
        if not (entry / "app.py").is_file():
            continue
        module_name = f"apps.{entry.name}"
        module = importlib.import_module(module_name)
        app = getattr(module, "app", None)
        if isinstance(app, Application):
            discovered.append((app, module_name))
    return discovered


def build_registry(platform_hostname: str) -> AppRegistry:
    registry = AppRegistry(platform_hostname=platform_hostname)
    registry.register(console_app)
    for app, module_name in _discover_apps():
        registry.register(app, module_name=module_name)
    return registry


class AppReloadError(RuntimeError):
    pass


@dataclass(frozen=True, slots=True)
class AppReloadResult:
    app_id: str
    module_name: str
    previous: Application
    current: Application


class AppHotReloader:
    """Explicitly reload one registered application's complete Python package."""

    def __init__(self, registry: AppRegistry, services: Mapping[str, Any]) -> None:
        self.registry = registry
        self.services = services
        self._lock = threading.Lock()

    def reload(self, app_id: str) -> AppReloadResult:
        with self._lock:
            try:
                module_name = self.registry.module_name(app_id)
            except KeyError as exc:
                raise AppReloadError(str(exc)) from exc
            old_app = self.registry.get(app_id)
            old_modules = self._remove_module_tree(module_name)
            importlib.invalidate_caches()
            new_app: Application | None = None
            lifecycle_started = False
            try:
                module = importlib.import_module(module_name)
                candidate = getattr(module, "app", None)
                if not isinstance(candidate, Application):
                    raise AppReloadError(
                        f"Reloaded module {module_name!r} does not export an Application as 'app'"
                    )
                new_app = candidate
                if new_app.id != app_id:
                    raise AppReloadError(
                        f"Reloaded application id {new_app.id!r} does not match {app_id!r}"
                    )
                lifecycle_started = True
                if new_app.prepare is not None:
                    new_app.prepare(self.services)
                if new_app.activate is not None:
                    new_app.activate(self.services)
                self.registry.replace(app_id, new_app)
            except Exception as exc:
                if lifecycle_started and new_app is not None and new_app.deactivate is not None:
                    try:
                        new_app.deactivate(self.services)
                    except Exception:
                        logging.exception("Failed to deactivate rejected app %s", app_id)
                self._restore_module_tree(module_name, old_modules)
                if isinstance(exc, AppReloadError):
                    raise
                raise AppReloadError(f"Failed to reload {app_id}: {exc}") from exc

            if old_app.deactivate is not None:
                try:
                    old_app.deactivate(self.services)
                except Exception:
                    logging.exception("Failed to deactivate previous app %s", app_id)
            return AppReloadResult(
                app_id=app_id,
                module_name=module_name,
                previous=old_app,
                current=new_app,
            )

    @staticmethod
    def _remove_module_tree(module_name: str) -> dict[str, ModuleType]:
        prefix = f"{module_name}."
        names = [name for name in sys.modules if name == module_name or name.startswith(prefix)]
        previous = {name: sys.modules[name] for name in names}
        for name in sorted(names, key=len, reverse=True):
            del sys.modules[name]
        return previous

    @staticmethod
    def _restore_module_tree(
        module_name: str,
        previous: Mapping[str, ModuleType],
    ) -> None:
        prefix = f"{module_name}."
        for name in [
            name for name in sys.modules if name == module_name or name.startswith(prefix)
        ]:
            del sys.modules[name]
        sys.modules.update(previous)
        parent_name, _, child_name = module_name.rpartition(".")
        parent = sys.modules.get(parent_name)
        restored = previous.get(module_name)
        if parent is not None and restored is not None:
            setattr(parent, child_name, restored)


__all__ = ["AppHotReloader", "AppReloadError", "AppReloadResult", "build_registry"]
