from __future__ import annotations

import importlib
import logging
import os
import selectors
import subprocess
import sys
import threading
import time
from dataclasses import dataclass
from pathlib import Path
from types import ModuleType
from typing import Any, Callable, Mapping

from server.app_base import AppRegistry, AppRevision, Application
from server.console import app as console_app


DEFAULT_APPS_DIR = Path(__file__).resolve().parent.parent / "apps"


def _discover_module_names(
    apps_dir: Path = DEFAULT_APPS_DIR,
    package_root: str = "apps",
) -> tuple[str, ...]:
    if not apps_dir.is_dir():
        return ()
    return tuple(
        f"{package_root}.{entry.name}"
        for entry in sorted(p for p in apps_dir.iterdir() if p.is_dir())
        if not entry.name.startswith(("_", ".")) and (entry / "app.py").is_file()
    )


def _app_directory(module_name: str, apps_dir: Path, package_root: str) -> Path:
    prefix = f"{package_root}."
    if not module_name.startswith(prefix):
        raise AppReloadError(f"Application module is outside {package_root!r}: {module_name}")
    return apps_dir.joinpath(*module_name[len(prefix):].split("."))


def _read_revision(app_dir: Path) -> AppRevision | None:
    if not (app_dir / ".git").exists():
        return None
    try:
        result = subprocess.run(
            ["git", "-C", str(app_dir), "log", "-1", "--format=%H%x00%s"],
            capture_output=True,
            check=True,
            text=True,
            timeout=10,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    commit_id, separator, commit_message = result.stdout.strip().partition("\0")
    if not separator or not commit_id:
        return None
    return AppRevision(commit_id=commit_id, commit_message=commit_message)


def _discover_apps() -> list[tuple[Application, str, AppRevision | None]]:
    discovered: list[tuple[Application, str, AppRevision | None]] = []
    for module_name in _discover_module_names():
        module = importlib.import_module(module_name)
        app = getattr(module, "app", None)
        if isinstance(app, Application):
            discovered.append((
                app,
                module_name,
                _read_revision(_app_directory(module_name, DEFAULT_APPS_DIR, "apps")),
            ))
    return discovered


def build_registry(platform_hostname: str) -> AppRegistry:
    registry = AppRegistry(platform_hostname=platform_hostname)
    registry.register(console_app)
    for app, module_name, revision in _discover_apps():
        registry.register(app, module_name=module_name, revision=revision)
    return registry


class AppReloadError(RuntimeError):
    pass


@dataclass(frozen=True, slots=True)
class AppReloadResult:
    app_id: str
    module_name: str
    previous: Application
    current: Application


@dataclass(frozen=True, slots=True)
class AppListChangeResult:
    added: tuple[str, ...]
    removed: tuple[str, ...]
    unchanged: tuple[str, ...]


class AppHotReloader:
    """Explicitly reload one registered application's complete Python package."""

    def __init__(
        self,
        registry: AppRegistry,
        services: Mapping[str, Any],
        *,
        apps_dir: Path = DEFAULT_APPS_DIR,
        package_root: str = "apps",
    ) -> None:
        self.registry = registry
        self.services = services
        self.apps_dir = apps_dir
        self.package_root = package_root
        self._lock = threading.Lock()

    def reload(self, app_id: str) -> AppReloadResult:
        with self._lock:
            return self._reload_locked(app_id)

    def _reload_locked(self, app_id: str) -> AppReloadResult:
        try:
            module_name = self.registry.module_name(app_id)
        except KeyError as exc:
            raise AppReloadError(str(exc)) from exc
        app_dir = _app_directory(module_name, self.apps_dir, self.package_root)
        old_app = self.registry.get(app_id)
        old_generation = self.registry.loaded_at(app_id)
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
            self.registry.replace(app_id, new_app, revision=_read_revision(app_dir))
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

        realtime = self.services.get("realtime")
        if realtime is not None:
            try:
                realtime.disconnect_app(app_id, generation=old_generation, reason="app_reload")
            except Exception:
                logging.exception("Failed to disconnect reloaded app %s", app_id)
        if old_app.deactivate is not None:
            try:
                old_app.deactivate(self.services)
            except Exception:
                logging.exception("Failed to deactivate previous app %s", app_id)
        return AppReloadResult(
            app_id=app_id, module_name=module_name, previous=old_app, current=new_app,
        )

    def reload_from_git(
        self,
        app_id: str,
        output: Callable[[str, str], None],
        *,
        timeout: float = 600,
        max_output_bytes: int = 5 * 1024 * 1024,
    ) -> AppReloadResult:
        with self._lock:
            try:
                module_name = self.registry.module_name(app_id)
            except KeyError as exc:
                raise AppReloadError(str(exc)) from exc
            app_dir = _app_directory(module_name, self.apps_dir, self.package_root).resolve()
            repo_root = self._git_repository_root(app_dir)
            if repo_root != app_dir:
                raise AppReloadError(
                    f"Git reload requires an independent repository rooted at {app_dir}"
                )
            deadline = time.monotonic() + timeout
            self._stream_command(
                ["git", "pull", "--ff-only"], repo_root,
                lambda chunk: output("git", chunk), deadline, max_output_bytes,
            )
            script = repo_root / "MoEngine_reload.sh"
            if script.is_file():
                self._stream_command(
                    ["/bin/sh", str(script)], repo_root,
                    lambda chunk: output("hook", chunk), deadline, max_output_bytes,
                )
            else:
                output("hook", "MoEngine_reload.sh not found; skipping build hook.\n")
            return self._reload_locked(app_id)

    @staticmethod
    def _git_repository_root(app_dir: Path) -> Path:
        if not (app_dir / ".git").exists():
            raise AppReloadError(
                f"Application does not have its own Git repository: {app_dir}"
            )
        try:
            result = subprocess.run(
                ["git", "-C", str(app_dir), "rev-parse", "--show-toplevel"],
                capture_output=True, check=True, text=True, timeout=10,
            )
        except (OSError, subprocess.SubprocessError) as exc:
            raise AppReloadError(f"Application is not in a Git repository: {exc}") from exc
        return Path(result.stdout.strip()).resolve()

    @staticmethod
    def _stream_command(
        command: list[str],
        cwd: Path,
        output: Callable[[str], None],
        deadline: float,
        max_output_bytes: int,
    ) -> None:
        try:
            process = subprocess.Popen(
                command,
                cwd=cwd,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
            )
        except OSError as exc:
            raise AppReloadError(f"Could not start {command[0]}: {exc}") from exc
        assert process.stdout is not None
        selector = selectors.DefaultSelector()
        selector.register(process.stdout, selectors.EVENT_READ)
        emitted = 0
        try:
            while process.poll() is None:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    process.kill()
                    raise AppReloadError(f"Command timed out: {' '.join(command)}")
                for key, _ in selector.select(min(0.25, remaining)):
                    chunk = os.read(key.fileobj.fileno(), 8192)
                    if not chunk:
                        continue
                    emitted += len(chunk)
                    if emitted > max_output_bytes:
                        process.kill()
                        raise AppReloadError("Command output exceeded the 5 MiB limit")
                    output(chunk.decode("utf-8", errors="replace"))
            trailing = process.stdout.read()
            if trailing:
                emitted += len(trailing)
                if emitted > max_output_bytes:
                    raise AppReloadError("Command output exceeded the 5 MiB limit")
                output(trailing.decode("utf-8", errors="replace"))
        finally:
            selector.close()
            if process.poll() is None:
                process.kill()
            process.wait()
        if process.returncode != 0:
            raise AppReloadError(
                f"Command exited with status {process.returncode}: {' '.join(command)}"
            )

    def detect_app_list_change(self) -> AppListChangeResult:
        """Apply app-package additions/removals without reloading existing packages."""
        with self._lock:
            registered = dict(self.registry.reloadable_modules())
            registered_by_module = {
                module_name: app_id for app_id, module_name in registered.items()
            }
            discovered = set(_discover_module_names(self.apps_dir, self.package_root))
            known = set(registered_by_module)
            removed_modules = known - discovered
            added_modules = discovered - known
            unchanged_modules = known & discovered
            remove_app_ids = {
                registered_by_module[module_name] for module_name in removed_modules
            }
            removed_generations = {
                app_id: self.registry.loaded_at(app_id) for app_id in remove_app_ids
            }

            additions: list[tuple[Application, str, AppRevision | None]] = []
            lifecycle_started: list[Application] = []
            imported_modules: list[str] = []
            try:
                for module_name in sorted(added_modules):
                    importlib.invalidate_caches()
                    imported_modules.append(module_name)
                    module = importlib.import_module(module_name)
                    candidate = getattr(module, "app", None)
                    if not isinstance(candidate, Application):
                        raise AppReloadError(
                            f"Discovered module {module_name!r} does not export "
                            "an Application as 'app'"
                        )
                    lifecycle_started.append(candidate)
                    if candidate.prepare is not None:
                        candidate.prepare(self.services)
                    if candidate.activate is not None:
                        candidate.activate(self.services)
                    additions.append((
                        candidate,
                        module_name,
                        _read_revision(_app_directory(module_name, self.apps_dir, self.package_root)),
                    ))

                removed = self.registry.apply_app_list_changes(
                    remove_app_ids=remove_app_ids,
                    additions=tuple(additions),
                )
            except Exception as exc:
                for application in reversed(lifecycle_started):
                    if application.deactivate is not None:
                        try:
                            application.deactivate(self.services)
                        except Exception:
                            logging.exception(
                                "Failed to deactivate rejected app %s", application.id
                            )
                for module_name in imported_modules:
                    self._remove_module_tree(module_name)
                if isinstance(exc, AppReloadError):
                    raise
                raise AppReloadError(f"Failed to update app list: {exc}") from exc

            realtime = self.services.get("realtime")
            for app_id, application in removed.items():
                if realtime is not None:
                    try:
                        realtime.disconnect_app(
                            app_id,
                            generation=removed_generations[app_id],
                            reason="app_removed",
                        )
                    except Exception:
                        logging.exception("Failed to disconnect removed app %s", app_id)
                if application.deactivate is not None:
                    try:
                        application.deactivate(self.services)
                    except Exception:
                        logging.exception("Failed to deactivate removed app %s", app_id)
            for module_name in removed_modules:
                self._remove_module_tree(module_name)

            return AppListChangeResult(
                added=tuple(sorted(application.id for application, _, _ in additions)),
                removed=tuple(sorted(remove_app_ids)),
                unchanged=tuple(
                    sorted(registered_by_module[name] for name in unchanged_modules)
                ),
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


__all__ = [
    "AppHotReloader",
    "AppListChangeResult",
    "AppReloadError",
    "AppReloadResult",
    "build_registry",
]
