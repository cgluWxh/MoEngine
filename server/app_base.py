from __future__ import annotations

import time
from dataclasses import dataclass, field
from threading import Lock
from types import MappingProxyType
from typing import TYPE_CHECKING, Any, Callable, Literal, Mapping
from urllib.parse import urlsplit

from server.hosts import parse_host_claim, resolve_host_claim


AuthMode = Literal["user", "user_or_public", "public", "system"]
RealtimeAccessMode = Literal["public"]
ActionHandler = Callable[["ActionContext", dict[str, Any]], Any]
JobHandler = Callable[["JobContext", dict[str, Any]], Any]
InboundHandler = Callable[["InboundContext", "InboundMessage"], Any]

if TYPE_CHECKING:
    from server.auth import Principal
    from server.records import RecordProjectionContext, RecordWrite

RecordProjector = Callable[["RecordProjectionContext", "RecordWrite"], None]
HttpHandler = Callable[["HttpContext"], Any]
AppLifecycleHandler = Callable[[Mapping[str, Any]], Any]
RealtimeHandler = Callable[["RealtimeContext", Any], Any]


@dataclass(frozen=True, slots=True)
class RealtimeConfig:
    enabled: bool = False
    access: RealtimeAccessMode = "public"
    client_broadcast: bool = True
    max_payload_bytes: int = 64 * 1024
    messages_per_second: int = 30

    def __post_init__(self) -> None:
        if self.access != "public":
            raise ValueError("Only public realtime access is supported in protocol v1")
        if self.max_payload_bytes < 1:
            raise ValueError("max_payload_bytes must be positive")
        if self.messages_per_second < 1:
            raise ValueError("messages_per_second must be positive")


@dataclass(frozen=True, slots=True)
class CollectionConfig:
    name: str
    tombstone_ttl_days: int = 30


@dataclass(frozen=True, slots=True)
class AppConfig:
    id: str
    display_name: str
    hosts: tuple[str, ...] | str = ()
    origins: tuple[str, ...] = ()
    callback_urls: tuple[str, ...] = ()
    client_config: Mapping[str, Any] = field(default_factory=dict)
    collections: tuple[CollectionConfig, ...] = ()
    realtime: RealtimeConfig = field(default_factory=RealtimeConfig)

    def __post_init__(self) -> None:
        if not self.id or not self.id.replace("-", "").replace("_", "").isalnum():
            raise ValueError(f"Invalid app id: {self.id!r}")
        if not self.display_name.strip() or len(self.display_name.strip()) > 120:
            raise ValueError("App display name must be between 1 and 120 characters")
        if isinstance(self.hosts, str):
            object.__setattr__(self, "hosts", (self.hosts,))
        for raw_claim in self.hosts:
            parse_host_claim(raw_claim)
        for callback_url in self.callback_urls:
            parsed = urlsplit(callback_url)
            if parsed.scheme not in {"http", "https"} or not parsed.netloc or parsed.fragment:
                raise ValueError(f"Invalid callback URL: {callback_url!r}")
            origin = f"{parsed.scheme}://{parsed.netloc}"
            if origin not in self.origins:
                raise ValueError(
                    f"Callback origin must also be registered in origins: {callback_url!r}"
                )

    @property
    def effective_display_name(self) -> str:
        return self.display_name.strip()


@dataclass(frozen=True, slots=True)
class ActionContext:
    app_id: str
    user_id: int | None
    space_id: str | None
    services: Any


@dataclass(frozen=True, slots=True)
class JobContext:
    app_id: str
    user_id: int | None
    services: Any


@dataclass(frozen=True, slots=True)
class InboundMessage:
    text: str
    channel: str
    endpoint_id: str
    sender_id: str | None
    external_message_id: str
    raw: Mapping[str, Any] = field(default_factory=dict)


@dataclass(frozen=True, slots=True)
class InboundContext:
    app_id: str
    user_id: int
    endpoint_id: str
    services: Any
    # The handler's return value is the normal, cross-channel reply.  This
    # callback is deliberately separate: it is only available on channels
    # that can send an additional reply after the handler has returned.
    extra_reply: Callable[[str], Any] | None = None


@dataclass(frozen=True, slots=True)
class HttpContext:
    app_id: str
    host: str
    request: Any
    principal: "Principal | None"
    services: Mapping[str, Any]


@dataclass(frozen=True, slots=True)
class RealtimeContext:
    app_id: str
    room_id: str
    connection_id: str
    generation: float
    room: Any
    services: Mapping[str, Any]


@dataclass(frozen=True, slots=True)
class RegisteredAction:
    name: str
    auth: AuthMode
    handler: ActionHandler


@dataclass(frozen=True, slots=True)
class InboundRouteDeclaration:
    prefix: str | None = None
    handler_name: str = "message"
    strip_prefix: bool = True
    is_fallback: bool = False


@dataclass(slots=True)
class Application:
    config: AppConfig
    actions: dict[str, RegisteredAction] = field(default_factory=dict)
    jobs: dict[str, JobHandler] = field(default_factory=dict)
    inbound_handlers: dict[str, InboundHandler] = field(default_factory=dict)
    inbound_routes: list[InboundRouteDeclaration] = field(default_factory=list)
    record_projectors: dict[str, list[RecordProjector]] = field(default_factory=dict)
    realtime_handlers: dict[str, RealtimeHandler] = field(default_factory=dict)
    http_handler: HttpHandler | None = None
    prepare: AppLifecycleHandler | None = None
    activate: AppLifecycleHandler | None = None
    deactivate: AppLifecycleHandler | None = None

    @property
    def id(self) -> str:
        return self.config.id

    @property
    def display_name(self) -> str:
        return self.config.effective_display_name

    def action(self, name: str, *, auth: AuthMode = "user"):
        def decorator(handler: ActionHandler) -> ActionHandler:
            if name in self.actions:
                raise ValueError(f"Action already registered: {self.id}.{name}")
            self.actions[name] = RegisteredAction(name=name, auth=auth, handler=handler)
            return handler

        return decorator

    def job(self, name: str):
        def decorator(handler: JobHandler) -> JobHandler:
            if name in self.jobs:
                raise ValueError(f"Job already registered: {self.id}.{name}")
            self.jobs[name] = handler
            return handler

        return decorator

    def inbound(
        self,
        name: str,
        *,
        prefix: str | None = None,
        strip_prefix: bool = True,
        is_fallback: bool = False,
    ):
        def decorator(handler: InboundHandler) -> InboundHandler:
            if name in self.inbound_handlers:
                raise ValueError(f"Inbound handler already registered: {self.id}.{name}")
            self.inbound_handlers[name] = handler
            if prefix is not None or is_fallback:
                if prefix is not None and not prefix:
                    raise ValueError("Inbound route prefix must not be empty")
                if is_fallback and prefix is not None:
                    raise ValueError("A fallback inbound route must not declare a prefix")
                self.inbound_routes.append(InboundRouteDeclaration(
                    prefix=prefix,
                    handler_name=name,
                    strip_prefix=strip_prefix,
                    is_fallback=is_fallback,
                ))
            return handler

        return decorator

    def http(self, handler: HttpHandler) -> HttpHandler:
        """Register the single HTTP handler for this application's claimed hostnames."""
        if self.http_handler is not None:
            raise ValueError(f"HTTP handler already registered: {self.id}")
        ready = getattr(handler, "ensure_ready", None)
        if callable(ready):
            ready(self.id)
        self.http_handler = handler
        return handler

    def project_records(self, collection: str):
        def decorator(handler: RecordProjector) -> RecordProjector:
            self.record_projectors.setdefault(collection, []).append(handler)
            return handler

        return decorator

    def realtime(self, event: str):
        """Register a handler for one client-originated realtime event."""
        def decorator(handler: RealtimeHandler) -> RealtimeHandler:
            if not self.config.realtime.enabled:
                raise ValueError(f"Realtime is not enabled for application {self.id!r}")
            if event in self.realtime_handlers:
                raise ValueError(f"Realtime event already registered: {self.id}.{event}")
            self.realtime_handlers[event] = handler
            return handler

        return decorator

    def project_record(
        self,
        context: "RecordProjectionContext",
        record: "RecordWrite",
    ) -> None:
        for handler in self.record_projectors.get(record.collection, ()):
            handler(context, record)


@dataclass(frozen=True, slots=True)
class _RegistryState:
    apps: Mapping[str, Application]
    hosts: Mapping[str, str]
    origins: frozenset[str]
    modules: Mapping[str, str]
    loaded_at: Mapping[str, float]
    revisions: Mapping[str, "AppRevision | None"]


@dataclass(frozen=True, slots=True)
class AppRevision:
    commit_id: str
    commit_message: str


class AppRegistry:
    def __init__(
        self,
        *,
        platform_hostname: str | None = None,
        app_hostname_suffix: str | None = None,
    ) -> None:
        self._platform_hostname = platform_hostname
        self._app_hostname_suffix = app_hostname_suffix or platform_hostname
        self._write_lock = Lock()
        self._state = self._new_state({}, {}, {}, {}, {})

    def register(
        self,
        application: Application,
        *,
        module_name: str | None = None,
        revision: AppRevision | None = None,
    ) -> None:
        with self._write_lock:
            state = self._state
            if application.id in state.apps:
                raise ValueError(f"Application already registered: {application.id}")
            apps = dict(state.apps)
            apps[application.id] = application
            modules = dict(state.modules)
            loaded_at = dict(state.loaded_at)
            revisions = dict(state.revisions)
            if module_name is not None:
                modules[application.id] = module_name
            loaded_at[application.id] = time.time()
            revisions[application.id] = revision
            self._state = self._build_state(apps, modules, loaded_at, revisions)

    def replace(
        self,
        app_id: str,
        application: Application,
        *,
        revision: AppRevision | None = None,
    ) -> Application:
        if application.id != app_id:
            raise ValueError(
                f"Reloaded application id {application.id!r} does not match {app_id!r}"
            )
        with self._write_lock:
            state = self._state
            if app_id not in state.apps:
                raise KeyError(f"Unknown application: {app_id}")
            apps = dict(state.apps)
            previous = apps[app_id]
            apps[app_id] = application
            loaded_at = dict(state.loaded_at)
            revisions = dict(state.revisions)
            loaded_at[app_id] = time.time()
            revisions[app_id] = revision
            self._state = self._build_state(
                apps, dict(state.modules), loaded_at, revisions
            )
            return previous

    def module_name(self, app_id: str) -> str:
        state = self._state
        try:
            return state.modules[app_id]
        except KeyError as exc:
            if app_id not in state.apps:
                raise KeyError(f"Unknown application: {app_id}") from exc
            raise KeyError(f"Application is not reloadable: {app_id}") from exc

    def reloadable_modules(self) -> Mapping[str, str]:
        """Return a stable app-id to package-name snapshot."""
        return self._state.modules

    def loaded_at(self, app_id: str) -> float:
        try:
            return self._state.loaded_at[app_id]
        except KeyError as exc:
            raise KeyError(f"Unknown application: {app_id}") from exc

    def revision(self, app_id: str) -> AppRevision | None:
        if app_id not in self._state.apps:
            raise KeyError(f"Unknown application: {app_id}")
        return self._state.revisions.get(app_id)

    def apply_app_list_changes(
        self,
        *,
        remove_app_ids: set[str],
        additions: tuple[tuple[Application, str, AppRevision | None], ...],
    ) -> Mapping[str, Application]:
        """Atomically remove and add discovered application packages."""
        with self._write_lock:
            state = self._state
            apps = dict(state.apps)
            modules = dict(state.modules)
            loaded_at = dict(state.loaded_at)
            revisions = dict(state.revisions)
            removed: dict[str, Application] = {}
            for app_id in remove_app_ids:
                if app_id not in modules:
                    raise ValueError(f"Application is not reloadable: {app_id}")
                removed[app_id] = apps.pop(app_id)
                modules.pop(app_id)
                loaded_at.pop(app_id)
                revisions.pop(app_id, None)
            now = time.time()
            for application, module_name, revision in additions:
                if application.id in apps:
                    raise ValueError(
                        f"Application already registered: {application.id}"
                    )
                apps[application.id] = application
                modules[application.id] = module_name
                loaded_at[application.id] = now
                revisions[application.id] = revision
            self._state = self._build_state(apps, modules, loaded_at, revisions)
            return MappingProxyType(removed)

    def is_origin_allowed(self, origin: str) -> bool:
        return origin in self._state.origins

    def _build_state(
        self,
        apps: dict[str, Application],
        modules: dict[str, str],
        loaded_at: dict[str, float],
        revisions: dict[str, AppRevision | None],
    ) -> _RegistryState:
        hosts: dict[str, str] = {}
        for application in apps.values():
            self._add_host_claims(hosts, application)
        origins = frozenset(
            origin for application in apps.values() for origin in application.config.origins
        )
        return self._new_state(apps, hosts, modules, loaded_at, revisions, origins)

    def _add_host_claims(self, hosts: dict[str, str], application: Application) -> None:
        if self._platform_hostname is None:
            if application.config.hosts:
                raise ValueError(
                    f"Cannot register host claims for {application.id}: "
                    "platform hostname is not configured"
                )
        else:
            seen: set[str] = set()
            for raw_claim in application.config.hosts:
                hostname = resolve_host_claim(raw_claim, self._app_hostname_suffix)
                if hostname in seen:
                    continue
                if hostname == self._platform_hostname:
                    raise ValueError(
                        f"{application.id} cannot claim the platform hostname {hostname!r}"
                    )
                existing = hosts.get(hostname)
                if existing is not None:
                    raise ValueError(
                        f"Hostname {hostname!r} is already claimed by {existing!r} "
                        f"and cannot also be claimed by {application.id!r}"
                    )
                seen.add(hostname)
                hosts[hostname] = application.id

    @staticmethod
    def _new_state(
        apps: dict[str, Application],
        hosts: dict[str, str],
        modules: dict[str, str],
        loaded_at: dict[str, float],
        revisions: dict[str, AppRevision | None],
        origins: frozenset[str] = frozenset(),
    ) -> _RegistryState:
        return _RegistryState(
            apps=MappingProxyType(apps),
            hosts=MappingProxyType(hosts),
            origins=origins,
            modules=MappingProxyType(modules),
            loaded_at=MappingProxyType(loaded_at),
            revisions=MappingProxyType(revisions),
        )

    def get(self, app_id: str) -> Application:
        state = self._state
        try:
            return state.apps[app_id]
        except KeyError as exc:
            raise KeyError(f"Unknown application: {app_id}") from exc

    def app_for_host(self, hostname: str) -> Application | None:
        state = self._state
        app_id = state.hosts.get(hostname)
        if app_id is None:
            return None
        return state.apps[app_id]

    def all(self) -> tuple[Application, ...]:
        return tuple(self._state.apps.values())
