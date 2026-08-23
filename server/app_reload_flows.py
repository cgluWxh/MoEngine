from __future__ import annotations

import logging
import secrets
import threading
import time
from dataclasses import dataclass
from typing import Any

from server.app_registry import AppHotReloader


logger = logging.getLogger(__name__)


def _flow_label(flow_id: str) -> str:
    return flow_id[:15]


@dataclass(slots=True)
class _Flow:
    id: str
    app_id: str | None
    mode: str
    created_at: float
    repository_url: str | None = None
    status: str = "pending"


class AppReloadFlowError(RuntimeError):
    pass


class AppReloadFlowManager:
    """Short-lived, capability-addressed app reload jobs streamed over Realtime."""

    def __init__(self, reloader: AppHotReloader) -> None:
        self.reloader = reloader
        self._flows: dict[str, _Flow] = {}
        self._reserved_apps: set[str] = set()
        self._lock = threading.Lock()

    def create(self, app_id: str, mode: str) -> str:
        if mode not in {"local", "git"}:
            raise AppReloadFlowError(f"Unsupported reload mode: {mode}")
        try:
            self.reloader.registry.module_name(app_id)
        except KeyError as exc:
            raise AppReloadFlowError(str(exc)) from exc
        with self._lock:
            if app_id in self._reserved_apps:
                raise AppReloadFlowError(f"Application {app_id!r} already has a reload in progress")
            flow_id = f"reload-{secrets.token_hex(24)}"
            self._flows[flow_id] = _Flow(flow_id, app_id, mode, time.time())
            self._reserved_apps.add(app_id)
        logger.info(
            "App reload flow created flow=%s app=%s mode=%s status=pending",
            _flow_label(flow_id), app_id, mode,
        )
        timer = threading.Timer(60, self._expire_pending, args=(flow_id,))
        timer.daemon = True
        timer.start()
        return flow_id

    def create_install(self, repository_url: str) -> str:
        try:
            normalized_url, _ = self.reloader.normalize_github_url(repository_url)
        except Exception as exc:
            raise AppReloadFlowError(str(exc)) from exc
        flow_id = f"install-{secrets.token_hex(24)}"
        with self._lock:
            self._flows[flow_id] = _Flow(
                flow_id, None, "install", time.time(), normalized_url
            )
        logger.info("App install flow created flow=%s", _flow_label(flow_id))
        timer = threading.Timer(60, self._expire_pending, args=(flow_id,))
        timer.daemon = True
        timer.start()
        return flow_id

    def start(self, flow_id: str, room: Any) -> None:
        logger.info(
            "App reload start requested flow=%s room=%s",
            _flow_label(flow_id), _flow_label(str(room.id)),
        )
        with self._lock:
            flow = self._flows.get(flow_id)
            if flow is None or flow.status != "pending" or room.id != flow_id:
                logger.warning(
                    "App reload start rejected flow=%s exists=%s status=%s room_match=%s",
                    _flow_label(flow_id), flow is not None,
                    flow.status if flow is not None else None, room.id == flow_id,
                )
                raise AppReloadFlowError("Unknown, expired, or already started reload flow")
            flow.status = "running"
        thread = threading.Thread(
            target=self._run,
            args=(flow, room),
            name=f"moengine-{flow.id}",
            daemon=True,
        )
        thread.start()
        logger.info(
            "App reload worker started flow=%s app=%s mode=%s thread=%s",
            _flow_label(flow.id), flow.app_id, flow.mode, thread.name,
        )

    def _run(self, flow: _Flow, room: Any) -> None:
        def emit(kind: str, stage: str, **payload: Any) -> None:
            room.emit("app-reload", {
                "flow_id": flow.id,
                "app_id": flow.app_id,
                "mode": flow.mode,
                "type": kind,
                "stage": stage,
                **payload,
            })

        try:
            logger.info(
                "App reload executing flow=%s app=%s mode=%s",
                _flow_label(flow.id), flow.app_id, flow.mode,
            )
            if flow.mode == "install":
                assert flow.repository_url is not None
                emit("stage", "git", message="Cloning GitHub repository")
                installed = self.reloader.install_from_github(
                    flow.repository_url,
                    lambda stage, chunk: emit("output", stage, chunk=chunk),
                )
                flow.app_id = installed.app_id
                revision = self.reloader.registry.revision(installed.app_id)
                if revision is not None:
                    emit(
                        "revision", "after", commit_id=revision.commit_id,
                        commit_message=revision.commit_message,
                    )
                emit(
                    "done", "complete", message="Application installation completed",
                    app={
                        "id": installed.application.id,
                        "display_name": installed.application.display_name,
                        "loaded_at": self.reloader.registry.loaded_at(installed.app_id),
                    },
                )
                logger.info(
                    "App install completed flow=%s app=%s module=%s",
                    _flow_label(flow.id), installed.app_id, installed.module_name,
                )
                return

            assert flow.app_id is not None
            before = self.reloader.registry.revision(flow.app_id)
            emit("stage", "starting", message=f"Starting {flow.mode} reload")
            if before is not None:
                emit(
                    "revision", "before", commit_id=before.commit_id,
                    commit_message=before.commit_message,
                )
            if flow.mode == "git":
                emit("stage", "git", message="Pulling the current branch")
                result = self.reloader.reload_from_git(
                    flow.app_id,
                    lambda stage, chunk: emit("output", stage, chunk=chunk),
                )
            else:
                emit("stage", "reload", message="Reloading the local application package")
                result = self.reloader.reload(flow.app_id)
            after = self.reloader.registry.revision(flow.app_id)
            if after is not None:
                emit(
                    "revision", "after", commit_id=after.commit_id,
                    commit_message=after.commit_message,
                )
            emit(
                "done", "complete", message="Application reload completed",
                app={
                    "id": result.current.id,
                    "display_name": result.current.display_name,
                    "loaded_at": self.reloader.registry.loaded_at(flow.app_id),
                },
            )
            logger.info(
                "App reload completed flow=%s app=%s mode=%s",
                _flow_label(flow.id), flow.app_id, flow.mode,
            )
        except Exception as exc:
            logger.exception(
                "App reload failed flow=%s app=%s mode=%s",
                _flow_label(flow.id), flow.app_id, flow.mode,
            )
            emit("error", "failed", message=str(exc))
        finally:
            with self._lock:
                flow.status = "finished"
                if flow.app_id is not None:
                    self._reserved_apps.discard(flow.app_id)
            timer = threading.Timer(60, self._remove, args=(flow.id,))
            timer.daemon = True
            timer.start()

    def _expire_pending(self, flow_id: str) -> None:
        with self._lock:
            flow = self._flows.get(flow_id)
            if flow is None or flow.status != "pending":
                return
            self._flows.pop(flow_id, None)
            if flow.app_id is not None:
                self._reserved_apps.discard(flow.app_id)
        logger.warning(
            "App reload flow expired before start flow=%s app=%s mode=%s",
            _flow_label(flow.id), flow.app_id, flow.mode,
        )

    def _remove(self, flow_id: str) -> None:
        with self._lock:
            self._flows.pop(flow_id, None)


__all__ = ["AppReloadFlowError", "AppReloadFlowManager"]
