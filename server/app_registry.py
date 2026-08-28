from __future__ import annotations

import importlib
import logging
import os
import re
import secrets
import selectors
import subprocess
import sys
import tempfile
import threading
import time
from dataclasses import dataclass
from pathlib import Path
from types import ModuleType
from typing import Any, Callable, Mapping
from urllib.parse import urlsplit, urlunsplit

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


def build_registry(
    platform_hostname: str,
    app_hostname_suffix: str | None = None,
) -> AppRegistry:
    registry = AppRegistry(
        platform_hostname=platform_hostname,
        app_hostname_suffix=app_hostname_suffix,
    )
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
class AppInstallResult:
    app_id: str
    module_name: str
    directory: Path
    application: Application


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

    def install_from_github(
        self,
        repository_url: str,
        output: Callable[[str, str], None],
        *,
        timeout: float = 600,
        max_output_bytes: int = 5 * 1024 * 1024,
    ) -> AppInstallResult:
        repository_url, repository_name = self.normalize_github_url(repository_url)
        with self._lock:
            self.apps_dir.mkdir(parents=True, exist_ok=True)
            temporary = Path(tempfile.mkdtemp(prefix=".install-", dir=self.apps_dir))
            final_directory: Path | None = None
            module_name: str | None = None
            candidate: Application | None = None
            lifecycle_started = False
            deadline = time.monotonic() + timeout
            try:
                clone_environment = os.environ.copy()
                clone_environment["GIT_TERMINAL_PROMPT"] = "0"
                self._stream_command(
                    [
                        "git",
                        "-c", "protocol.allow=never",
                        "-c", "protocol.https.allow=always",
                        "clone", "--", repository_url, str(temporary),
                    ],
                    self.apps_dir,
                    lambda chunk: output("git", chunk),
                    deadline,
                    max_output_bytes,
                    env=clone_environment,
                )
                if not (temporary / ".git").exists():
                    raise AppReloadError("Cloned repository does not contain .git")
                if not (temporary / "app.py").is_file() or not (
                    temporary / "__init__.py"
                ).is_file():
                    raise AppReloadError(
                        "App repository root must contain app.py and __init__.py"
                    )
                script = temporary / "MoEngine_reload.sh"
                if script.is_file():
                    self._stream_command(
                        ["/bin/sh", str(script)],
                        temporary,
                        lambda chunk: output("hook", chunk),
                        deadline,
                        max_output_bytes,
                    )
                else:
                    output("hook", "MoEngine_reload.sh not found; skipping build hook.\n")

                final_directory = self._available_app_directory(repository_name)
                os.replace(temporary, final_directory)
                module_name = f"{self.package_root}.{final_directory.name}"
                importlib.invalidate_caches()
                module = importlib.import_module(module_name)
                loaded = getattr(module, "app", None)
                if not isinstance(loaded, Application):
                    raise AppReloadError(
                        f"Installed module {module_name!r} does not export "
                        "an Application as 'app'"
                    )
                candidate = loaded
                lifecycle_started = True
                if candidate.prepare is not None:
                    candidate.prepare(self.services)
                if candidate.activate is not None:
                    candidate.activate(self.services)
                self.registry.apply_app_list_changes(
                    remove_app_ids=set(),
                    additions=((candidate, module_name, _read_revision(final_directory)),),
                )
                return AppInstallResult(
                    app_id=candidate.id,
                    module_name=module_name,
                    directory=final_directory,
                    application=candidate,
                )
            except Exception as exc:
                if lifecycle_started and candidate is not None and candidate.deactivate is not None:
                    try:
                        candidate.deactivate(self.services)
                    except Exception:
                        logging.exception("Failed to deactivate rejected installed app")
                if module_name is not None:
                    self._remove_module_tree(module_name)
                failed_directory = final_directory or temporary
                if failed_directory.exists():
                    hidden = self.apps_dir / f".failed-install-{secrets.token_hex(8)}"
                    try:
                        os.replace(failed_directory, hidden)
                    except OSError:
                        logging.exception("Failed to preserve rejected app at %s", hidden)
                if isinstance(exc, AppReloadError):
                    raise
                raise AppReloadError(f"Failed to install application: {exc}") from exc

    @staticmethod
    def normalize_github_url(repository_url: str) -> tuple[str, str]:
        raw = repository_url.strip()
        try:
            parsed = urlsplit(raw)
            port = parsed.port
        except ValueError as exc:
            raise AppReloadError("Invalid GitHub repository URL") from exc
        if (
            parsed.scheme != "https"
            or parsed.hostname is None
            or parsed.hostname.lower() != "github.com"
            or port is not None
            or parsed.username is not None
            or parsed.password is not None
            or parsed.query
            or parsed.fragment
        ):
            raise AppReloadError("Only public https://github.com/<owner>/<repo> URLs are supported")
        parts = [part for part in parsed.path.split("/") if part]
        if (
            len(parts) != 2
            or any(re.fullmatch(r"[A-Za-z0-9_.-]+", part) is None for part in parts)
            or any(part in {".", ".."} for part in parts)
        ):
            raise AppReloadError("GitHub URL must identify one owner and repository")
        repository_name = parts[1].removesuffix(".git")
        if not repository_name:
            raise AppReloadError("GitHub repository name must not be empty")
        normalized_path = f"/{parts[0]}/{repository_name}.git"
        return urlunsplit(("https", "github.com", normalized_path, "", "")), repository_name

    def _available_app_directory(self, repository_name: str) -> Path:
        base = re.sub(r"[^A-Za-z0-9_]", "_", repository_name).strip("_") or "app"
        if base[0].isdigit():
            base = f"app_{base}"
        existing = {entry.name.casefold() for entry in self.apps_dir.iterdir()}
        name = base
        suffix = 2
        while name.casefold() in existing:
            name = f"{base}_{suffix}"
            suffix += 1
        return self.apps_dir / name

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
        *,
        env: Mapping[str, str] | None = None,
    ) -> None:
        try:
            process = subprocess.Popen(
                command,
                cwd=cwd,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                env=env,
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
    "AppInstallResult",
    "AppListChangeResult",
    "AppReloadError",
    "AppReloadResult",
    "build_registry",
]
