from __future__ import annotations

import mimetypes
import re
from pathlib import Path
from typing import Any

from flask import redirect, send_file
from werkzeug.exceptions import MethodNotAllowed, NotFound
from werkzeug.utils import safe_join

from server.app_base import HttpContext

_HASHED_ASSET = re.compile(r"[.-][0-9a-fA-F]{8,}\.[a-zA-Z0-9]+$")
_SERVICE_WORKER_NAMES = frozenset(
    {"sw.js", "service-worker.js", "serviceworker.js"}
)


def file_server(
    *,
    root: str | Path,
    mount: str = "/",
    index: str = "index.html",
    spa_fallback: str | None = None,
    root_redirect: bool = False,
    allow_dotfiles: bool = False,
    allow_well_known: bool = False,
    html_cache: str = "no-cache",
    service_worker_cache: str = "no-cache",
    asset_cache: str = "public, max-age=31536000, immutable",
    default_cache: str = "public, max-age=300",
    service_worker_names: tuple[str, ...] = (),
) -> FileServer:
    """Factory for a platform HTTP handler that serves a prebuilt static site/SPA.

    Returns a callable that can be passed to ``Application.http``. ``root`` must be
    a directory of built artifacts; it is resolved to an absolute path at creation.
    """
    return FileServer(
        root=Path(root),
        mount=mount,
        index=index,
        spa_fallback=spa_fallback,
        root_redirect=root_redirect,
        allow_dotfiles=allow_dotfiles,
        allow_well_known=allow_well_known,
        html_cache=html_cache,
        service_worker_cache=service_worker_cache,
        asset_cache=asset_cache,
        default_cache=default_cache,
        service_worker_names=service_worker_names,
    )


class FileServer:
    def __init__(
        self,
        *,
        root: Path,
        mount: str = "/",
        index: str = "index.html",
        spa_fallback: str | None = None,
        root_redirect: bool = False,
        allow_dotfiles: bool = False,
        allow_well_known: bool = False,
        html_cache: str = "no-cache",
        service_worker_cache: str = "no-cache",
        asset_cache: str = "public, max-age=31536000, immutable",
        default_cache: str = "public, max-age=300",
        service_worker_names: tuple[str, ...] = (),
    ) -> None:
        self.root = Path(root).resolve()
        if not self.root.is_dir():
            raise ValueError(f"file_server root is not a directory: {self.root}")
        mount = mount or "/"
        if not mount.startswith("/"):
            mount = f"/{mount}"
        if mount != "/" and not mount.endswith("/"):
            mount = f"{mount}/"
        self.mount = mount
        self.index = index.lstrip("/") or "index.html"
        self.spa_fallback = spa_fallback.lstrip("/") if spa_fallback else None
        self.root_redirect = bool(root_redirect)
        self.allow_dotfiles = bool(allow_dotfiles)
        self.allow_well_known = bool(allow_well_known)
        self.html_cache = html_cache
        self.service_worker_cache = service_worker_cache
        self.asset_cache = asset_cache
        self.default_cache = default_cache
        self.service_worker_names = _SERVICE_WORKER_NAMES | frozenset(service_worker_names)

    def ensure_ready(self, app_id: str) -> None:
        if not self.root.is_dir():
            raise ValueError(
                f"App {app_id!r} file_server root is not a directory: {self.root}"
            )

    def __call__(self, context: HttpContext) -> Any:
        request = context.request
        if request.method not in ("GET", "HEAD"):
            return MethodNotAllowed(valid_methods=("GET", "HEAD"))
        raw_path = request.path or "/"
        if "\x00" in raw_path or "\\" in raw_path:
            raise NotFound()
        if self.root_redirect and raw_path == "/":
            return redirect(self.mount, code=308)
        rel = self._relative_path(raw_path)
        if rel is None:
            raise NotFound()
        directory_request = rel.endswith("/")
        if rel == "":
            rel = self.index
        elif directory_request:
            rel = f"{rel}{self.index}"
        if not self.allow_dotfiles and not self._dotfiles_allowed(rel):
            raise NotFound()
        joined = safe_join(str(self.root), rel)
        if joined is None:
            raise NotFound()
        target = Path(joined).resolve()
        resolved_root = self.root.resolve()
        if target != resolved_root and resolved_root not in target.parents:
            raise NotFound()
        if target.is_dir():
            target = (target / self.index).resolve()
            if resolved_root not in target.parents:
                raise NotFound()
        if not target.is_file():
            if self.spa_fallback and not directory_request and self._wants_html(request):
                target = self._entry_target()
            else:
                raise NotFound()
        return self._send(target)

    def _relative_path(self, path: str) -> str | None:
        if self.mount == "/":
            return path.lstrip("/")
        if path == self.mount.rstrip("/"):
            return ""
        if path.startswith(self.mount):
            return path[len(self.mount):]
        return None

    def _dotfiles_allowed(self, rel: str) -> bool:
        for segment in rel.split("/"):
            if not segment.startswith("."):
                continue
            if segment == ".well-known" and self.allow_well_known:
                continue
            return False
        return True

    def _entry_target(self) -> Path:
        target = (self.root / self.index).resolve()
        if not target.is_file():
            raise NotFound()
        return target

    @staticmethod
    def _wants_html(request) -> bool:
        return "text/html" in request.headers.get("Accept", "").lower()

    def _send(self, target: Path) -> Any:
        mimetype = mimetypes.guess_type(str(target))[0] or "application/octet-stream"
        response = send_file(
            target,
            mimetype=mimetype,
            conditional=True,
            as_attachment=False,
        )
        response.headers["Cache-Control"] = self._cache_for(target, mimetype)
        return response

    def _cache_for(self, target: Path, mimetype: str) -> str:
        name = target.name
        if mimetype.startswith("text/html"):
            return self.html_cache
        if (
            name in self.service_worker_names
            or name.startswith("sw.")
            or name.startswith("sw-")
            or name.startswith("service-worker")
        ):
            return self.service_worker_cache
        if _HASHED_ASSET.search(name):
            return self.asset_cache
        return self.default_cache


__all__ = ["file_server"]
