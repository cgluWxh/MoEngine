from __future__ import annotations

import json
import re
import threading
import time
from collections import deque
from dataclasses import dataclass, field
from typing import Any, Mapping
from urllib.parse import urlsplit

from flask import request
from flask_socketio import SocketIO, emit, join_room

from server.app_base import AppRegistry, RealtimeContext


NAMESPACE = "/realtime"
_ROOM_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$")
_EVENT_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$")


@dataclass(slots=True)
class ConnectionState:
    sid: str
    app_id: str
    room_id: str
    generation: float
    message_times: deque[float] = field(default_factory=deque)


class Room:
    def __init__(
        self,
        hub: "RealtimeHub",
        app_id: str,
        room_id: str,
        *,
        sender_id: str | None = None,
    ) -> None:
        hub.validate_room_id(room_id)
        self._hub = hub
        self.app_id = app_id
        self.id = room_id
        self._sender_id = sender_id

    def emit(
        self,
        event: str,
        data: Any,
        *,
        include_sender: bool = True,
    ) -> None:
        if not include_sender and self._sender_id is None:
            raise ValueError("include_sender=False is only valid inside a realtime handler")
        self._hub.emit_room(
            self.app_id, self.id, event, data,
            skip_sid=None if include_sender else self._sender_id,
        )

    def disconnect_all(self, *, reason: str = "room_closed") -> int:
        return self._hub.disconnect_room(self.app_id, self.id, reason=reason)


class AppRealtime:
    def __init__(self, hub: "RealtimeHub", app_id: str) -> None:
        self._hub = hub
        self.app_id = app_id

    def room(self, room_id: str) -> Room:
        return Room(self._hub, self.app_id, room_id)

    def disconnect_all(self, *, reason: str = "app_stopped") -> int:
        return self._hub.disconnect_app(self.app_id, reason=reason)


class RealtimeHub:
    """App-scoped, in-memory Socket.IO rooms for MoEngine applications."""

    def __init__(
        self,
        app: Any,
        registry: AppRegistry,
        services: Mapping[str, Any],
    ) -> None:
        self.registry = registry
        self.services = services
        # Socket.IO's coarse CORS gate is open because app-specific origins are
        # enforced during our connect handshake below.
        self.socketio = SocketIO(app, cors_allowed_origins="*", async_mode="threading")
        self._connections: dict[str, ConnectionState] = {}
        self._lock = threading.RLock()
        self.socketio.on_event("connect", self._connect, namespace=NAMESPACE)
        self.socketio.on_event("disconnect", self._disconnect, namespace=NAMESPACE)
        self.socketio.on_event("*", self._event, namespace=NAMESPACE)

    def for_app(self, app_id: str) -> AppRealtime:
        application = self.registry.get(app_id)
        if not application.config.realtime.enabled:
            raise ValueError(f"Realtime is not enabled for application {app_id!r}")
        return AppRealtime(self, app_id)

    @staticmethod
    def validate_room_id(room_id: str) -> None:
        if not isinstance(room_id, str) or _ROOM_RE.fullmatch(room_id) is None:
            raise ValueError("room_id must be 1-128 safe characters")

    @staticmethod
    def validate_event(event: str) -> None:
        if (
            not isinstance(event, str)
            or event.startswith("mo:")
            or _EVENT_RE.fullmatch(event) is None
        ):
            raise ValueError("event must be 1-128 safe characters and not use the mo: prefix")

    @staticmethod
    def _internal_room(app_id: str, room_id: str) -> str:
        return json.dumps([app_id, room_id], separators=(",", ":"))

    def emit_room(
        self,
        app_id: str,
        room_id: str,
        event: str,
        data: Any,
        *,
        skip_sid: str | None = None,
    ) -> None:
        self.validate_room_id(room_id)
        self.validate_event(event)
        application = self.registry.get(app_id)
        if not application.config.realtime.enabled:
            raise ValueError(f"Realtime is not enabled for application {app_id!r}")
        self._validate_payload(data, application.config.realtime.max_payload_bytes)
        self.socketio.emit(
            event, data, namespace=NAMESPACE,
            to=self._internal_room(app_id, room_id), skip_sid=skip_sid,
        )

    def disconnect_app(
        self,
        app_id: str,
        *,
        generation: float | None = None,
        reason: str = "app_reload",
    ) -> int:
        with self._lock:
            sids = [
                state.sid for state in self._connections.values()
                if state.app_id == app_id
                and (generation is None or state.generation == generation)
            ]
        for sid in sids:
            self.socketio.emit(
                "mo:disconnect", {"reason": reason, "reconnect": reason == "app_reload"},
                namespace=NAMESPACE, to=sid,
            )
            self.socketio.server.disconnect(sid, namespace=NAMESPACE)
        return len(sids)

    def disconnect_room(self, app_id: str, room_id: str, *, reason: str) -> int:
        with self._lock:
            sids = [
                state.sid for state in self._connections.values()
                if state.app_id == app_id and state.room_id == room_id
            ]
        for sid in sids:
            self.socketio.emit(
                "mo:disconnect", {"reason": reason, "reconnect": False},
                namespace=NAMESPACE, to=sid,
            )
            self.socketio.server.disconnect(sid, namespace=NAMESPACE)
        return len(sids)

    def _connect(self, auth: Any) -> bool:
        if not isinstance(auth, dict):
            return False
        app_id = auth.get("appId")
        room_id = auth.get("roomId")
        if auth.get("protocolVersion") != 1 or not isinstance(app_id, str):
            return False
        try:
            self.validate_room_id(room_id)
            application = self.registry.get(app_id)
        except (KeyError, ValueError):
            return False
        if not application.config.realtime.enabled or not self._origin_allowed(application):
            return False
        state = ConnectionState(
            sid=request.sid,
            app_id=app_id,
            room_id=room_id,
            generation=self.registry.loaded_at(app_id),
        )
        with self._lock:
            self._connections[request.sid] = state
        join_room(self._internal_room(app_id, room_id), namespace=NAMESPACE)
        emit("mo:ready", {"appId": app_id, "roomId": room_id, "protocolVersion": 1})
        return True

    def _disconnect(self, reason: str | None = None) -> None:
        with self._lock:
            self._connections.pop(request.sid, None)

    def _event(self, event: str, data: Any = None) -> None:
        with self._lock:
            state = self._connections.get(request.sid)
        if state is None:
            return
        try:
            self.validate_event(event)
            application = self.registry.get(state.app_id)
            if self.registry.loaded_at(state.app_id) != state.generation:
                self.socketio.server.disconnect(state.sid, namespace=NAMESPACE)
                return
            config = application.config.realtime
            self._validate_payload(data, config.max_payload_bytes)
            self._check_rate(state, config.messages_per_second)
            handler = application.realtime_handlers.get(event)
            room = Room(self, state.app_id, state.room_id, sender_id=state.sid)
            if handler is not None:
                handler(RealtimeContext(
                    app_id=state.app_id,
                    room_id=state.room_id,
                    connection_id=state.sid,
                    generation=state.generation,
                    room=room,
                    services=self.services,
                ), data)
            elif config.client_broadcast:
                room.emit(event, data, include_sender=False)
            else:
                emit("mo:error", {"code": "unknown_event", "event": event})
        except (KeyError, TypeError, ValueError) as exc:
            emit("mo:error", {"code": "invalid_event", "message": str(exc)})
        except Exception:
            self.socketio.server.logger.exception(
                "Realtime handler failed app_id=%s room_id=%s event=%s",
                state.app_id, state.room_id, event,
            )
            emit("mo:error", {"code": "handler_failed"})

    @staticmethod
    def _validate_payload(data: Any, max_bytes: int) -> None:
        try:
            size = len(json.dumps(data, ensure_ascii=False, separators=(",", ":")).encode())
        except (TypeError, ValueError) as exc:
            raise TypeError("payload must be JSON serializable") from exc
        if size > max_bytes:
            raise ValueError(f"payload exceeds {max_bytes} bytes")

    @staticmethod
    def _check_rate(state: ConnectionState, limit: int) -> None:
        now = time.monotonic()
        while state.message_times and state.message_times[0] <= now - 1:
            state.message_times.popleft()
        if len(state.message_times) >= limit:
            raise ValueError("message rate limit exceeded")
        state.message_times.append(now)

    @staticmethod
    def _origin_allowed(application: Any) -> bool:
        origin = request.headers.get("Origin")
        if origin is None:
            return True
        parsed = urlsplit(origin)
        normalized = f"{parsed.scheme}://{parsed.netloc}"
        return (
            normalized in application.config.origins
            or (parsed.scheme in {"http", "https"} and parsed.netloc == request.host)
        )


__all__ = ["AppRealtime", "NAMESPACE", "RealtimeHub", "Room"]
