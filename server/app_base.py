from __future__ import annotations

from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, Callable, Literal, Mapping
from urllib.parse import urlsplit


AuthMode = Literal["user", "user_or_public", "public", "system"]
ActionHandler = Callable[["ActionContext", dict[str, Any]], Any]
JobHandler = Callable[["JobContext", dict[str, Any]], Any]
InboundHandler = Callable[["InboundContext", "InboundMessage"], Any]

if TYPE_CHECKING:
    from server.records import RecordProjectionContext, RecordWrite

RecordProjector = Callable[["RecordProjectionContext", "RecordWrite"], None]


@dataclass(frozen=True, slots=True)
class CollectionConfig:
    name: str
    tombstone_ttl_days: int = 30


@dataclass(frozen=True, slots=True)
class AppConfig:
    id: str
    display_name: str
    origins: tuple[str, ...] = ()
    callback_urls: tuple[str, ...] = ()
    client_config: Mapping[str, Any] = field(default_factory=dict)
    collections: tuple[CollectionConfig, ...] = ()

    def __post_init__(self) -> None:
        if not self.id or not self.id.replace("-", "").replace("_", "").isalnum():
            raise ValueError(f"Invalid app id: {self.id!r}")
        if not self.display_name.strip() or len(self.display_name.strip()) > 120:
            raise ValueError("App display name must be between 1 and 120 characters")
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
    reply: Callable[[str], Any] | None = None


@dataclass(frozen=True, slots=True)
class RegisteredAction:
    name: str
    auth: AuthMode
    handler: ActionHandler


@dataclass(frozen=True, slots=True)
class InboundRouteDeclaration:
    prefix: str
    handler_name: str
    strip_prefix: bool = True


@dataclass(slots=True)
class Application:
    config: AppConfig
    actions: dict[str, RegisteredAction] = field(default_factory=dict)
    jobs: dict[str, JobHandler] = field(default_factory=dict)
    inbound_handlers: dict[str, InboundHandler] = field(default_factory=dict)
    inbound_routes: list[InboundRouteDeclaration] = field(default_factory=list)
    record_projectors: dict[str, list[RecordProjector]] = field(default_factory=dict)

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

    def inbound(self, name: str, *, prefix: str | None = None, strip_prefix: bool = True):
        def decorator(handler: InboundHandler) -> InboundHandler:
            if name in self.inbound_handlers:
                raise ValueError(f"Inbound handler already registered: {self.id}.{name}")
            self.inbound_handlers[name] = handler
            if prefix is not None:
                if not prefix:
                    raise ValueError("Inbound route prefix must not be empty")
                self.inbound_routes.append(InboundRouteDeclaration(
                    prefix=prefix,
                    handler_name=name,
                    strip_prefix=strip_prefix,
                ))
            return handler

        return decorator

    def project_records(self, collection: str):
        def decorator(handler: RecordProjector) -> RecordProjector:
            self.record_projectors.setdefault(collection, []).append(handler)
            return handler

        return decorator

    def project_record(
        self,
        context: "RecordProjectionContext",
        record: "RecordWrite",
    ) -> None:
        for handler in self.record_projectors.get(record.collection, ()):
            handler(context, record)


class AppRegistry:
    def __init__(self) -> None:
        self._apps: dict[str, Application] = {}

    def register(self, application: Application) -> None:
        if application.id in self._apps:
            raise ValueError(f"Application already registered: {application.id}")
        self._apps[application.id] = application

    def get(self, app_id: str) -> Application:
        try:
            return self._apps[app_id]
        except KeyError as exc:
            raise KeyError(f"Unknown application: {app_id}") from exc

    def all(self) -> tuple[Application, ...]:
        return tuple(self._apps.values())
