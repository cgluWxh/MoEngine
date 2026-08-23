from __future__ import annotations

import json
import secrets
import threading
import time
from dataclasses import asdict, dataclass
from typing import Any, Mapping, Protocol

import requests

from server.app_base import AppRegistry, InboundContext, InboundMessage
from server.db import Database


class NotificationError(ValueError):
    pass


class NotificationNotFound(NotificationError):
    pass


class PermanentDeliveryError(RuntimeError):
    pass


@dataclass(frozen=True, slots=True)
class DeliveryResult:
    provider_message_id: str | None = None
    response: Mapping[str, Any] | None = None


class Channel(Protocol):
    name: str
    capabilities: tuple[str, ...]

    def deliver(
        self, endpoint: Mapping[str, Any], notification: Mapping[str, Any]
    ) -> DeliveryResult: ...


class WebPushChannel:
    name = "webpush"
    capabilities = ("outbound",)

    def __init__(self, config: Mapping[str, Any]) -> None:
        self.private_key = str(config.get("vapid_private", ""))
        self.subject = str(config.get("vapid_subject", "mailto:admin@example.com"))
        self.fcm_proxy_base = str(
            config.get("webpush_fcm_proxy", "https://proxy.realtvop.top/any/fcm.googleapis.com")
        ).rstrip("/")

    def deliver(self, endpoint: Mapping[str, Any], notification: Mapping[str, Any]) -> DeliveryResult:
        if not self.private_key:
            raise PermanentDeliveryError("vapid_private is not configured")
        from pywebpush import WebPushException, webpush

        # Keep the stored browser subscription untouched. Some servers cannot
        # reach Google's push host directly, so only the delivery copy is
        # rewritten through the configured reverse proxy. VAPID aud must still
        # name Google's original origin, matching the legacy NoteKit behavior.
        subscription = json.loads(json.dumps(dict(endpoint)))
        claims: dict[str, str] = {"sub": self.subject}
        push_endpoint = subscription.get("endpoint")
        if isinstance(push_endpoint, str) and push_endpoint.startswith(
            "https://fcm.googleapis.com"
        ):
            subscription["endpoint"] = push_endpoint.replace(
                "https://fcm.googleapis.com", self.fcm_proxy_base, 1
            )
            claims["aud"] = "https://fcm.googleapis.com"
        payload_data = dict(notification.get("data") or {})
        try:
            response = webpush(
                subscription_info=subscription,
                data=json.dumps(
                    {
                        **payload_data,
                        "notificationId": notification["id"],
                        "appId": notification["app_id"],
                        "title": _required_notification_title(notification),
                        "body": notification["body"],
                    },
                    ensure_ascii=False,
                ),
                vapid_private_key=self.private_key,
                vapid_claims=claims,
                ttl=86400,
                headers={"Urgency": "high"},
            )
            return DeliveryResult(response={"status_code": getattr(response, "status_code", None)})
        except WebPushException as exc:
            status = getattr(getattr(exc, "response", None), "status_code", None)
            if status in {404, 410}:
                raise PermanentDeliveryError(f"Web Push subscription expired ({status})") from exc
            raise


class WeComChannel:
    name = "wecom"
    capabilities = ("outbound",)

    def __init__(self, config: Mapping[str, Any]) -> None:
        self.corp_id = str(config.get("wecom_corp_id", ""))
        self.corp_secret = str(config.get("wecom_corp_secret", ""))
        self.agent_id = int(config.get("wecom_agent_id", 0) or 0)
        self._token: str | None = None
        self._token_expires_at = 0.0
        self._lock = threading.Lock()

    def deliver(self, endpoint: Mapping[str, Any], notification: Mapping[str, Any]) -> DeliveryResult:
        user_id = str(endpoint.get("user_id", ""))
        if not self.corp_id or not self.corp_secret or not self.agent_id or not user_id:
            raise PermanentDeliveryError("WeCom channel or endpoint is not configured")
        result = self._send(user_id, notification, retry_token=True)
        if int(result.get("errcode", -1)) != 0:
            raise RuntimeError(f"WeCom: {result.get('errmsg', 'unknown error')}")
        return DeliveryResult(
            provider_message_id=str(result.get("msgid")) if result.get("msgid") else None,
            response=result,
        )

    def _send(self, user_id: str, notification: Mapping[str, Any], retry_token: bool) -> dict[str, Any]:
        token = self._access_token()
        response = requests.post(
            f"https://qyapi.weixin.qq.com/cgi-bin/message/send?access_token={token}",
            json={
                "touser": user_id,
                "msgtype": "text",
                "agentid": self.agent_id,
                "text": {"content": _text_message_content(notification)},
                "enable_duplicate_check": 1,
                "duplicate_check_interval": 1800,
            },
            timeout=20,
        )
        response.raise_for_status()
        result = response.json()
        if retry_token and result.get("errcode") in {40014, 42001}:
            with self._lock:
                self._token = None
            return self._send(user_id, notification, retry_token=False)
        return result

    def _access_token(self) -> str:
        with self._lock:
            if self._token and time.time() < self._token_expires_at:
                return self._token
            response = requests.get(
                "https://qyapi.weixin.qq.com/cgi-bin/gettoken",
                params={"corpid": self.corp_id, "corpsecret": self.corp_secret},
                timeout=20,
            )
            response.raise_for_status()
            result = response.json()
            if result.get("errcode") != 0:
                raise RuntimeError(f"WeCom token: {result.get('errmsg', 'unknown error')}")
            self._token = str(result["access_token"])
            self._token_expires_at = time.time() + int(result.get("expires_in", 7200)) - 120
            return self._token


class InboundOnlyChannel:
    capabilities = ("inbound",)

    def __init__(self, name: str) -> None:
        self.name = name

    def deliver(self, endpoint: Mapping[str, Any], notification: Mapping[str, Any]) -> DeliveryResult:
        raise PermanentDeliveryError(f"{self.name} does not support outbound notifications")


class ILinkChannel:
    name = "ilink"
    capabilities = ("outbound", "inbound")

    def __init__(self) -> None:
        self._send: Any = None

    def bind_sender(self, sender: Any) -> None:
        self._send = sender

    def deliver(self, endpoint: Mapping[str, Any], notification: Mapping[str, Any]) -> DeliveryResult:
        if self._send is None:
            raise RuntimeError("iLink runtime is not running")
        text = _text_message_content(notification, title_wrapper="**")
        result = self._send(str(endpoint.get("bot_user_id", "")), text)
        return DeliveryResult(response=result if isinstance(result, dict) else {})


class TelegramChannel:
    name = "telegram"
    capabilities = ("outbound", "inbound")

    def __init__(self) -> None:
        self._send: Any = None

    def bind_sender(self, sender: Any) -> None:
        self._send = sender

    def deliver(self, endpoint: Mapping[str, Any], notification: Mapping[str, Any]) -> DeliveryResult:
        if self._send is None:
            raise RuntimeError("Telegram runtime is not running")
        token = str(endpoint.get("bot_token", ""))
        chat_id = endpoint.get("chat_id")
        if not token or not isinstance(chat_id, int):
            raise PermanentDeliveryError("Telegram endpoint is not bound to a chat")
        text = _text_message_content(notification, title_wrapper="*")
        try:
            result = self._send(token, chat_id, text)
        except requests.HTTPError as exc:
            status = getattr(getattr(exc, "response", None), "status_code", None)
            description = ""
            response = getattr(exc, "response", None)
            if response is not None:
                try:
                    description = str(response.json().get("description", ""))
                except Exception:
                    description = ""
            if status == 403 or (status == 400 and "chat not found" in description):
                raise PermanentDeliveryError(f"Telegram chat unreachable ({status})") from exc
            raise
        return DeliveryResult(response=result if isinstance(result, dict) else {})


def _text_message_content(
    notification: Mapping[str, Any], *, title_wrapper: str = ""
) -> str:
    title = str(notification.get("title", "")).strip()
    body = str(notification["body"])
    if not title:
        app_id = str(notification.get("app_id", "")).strip()
        if app_id and app_id != "default":
            source = str(notification.get("app_name", "")).strip() or app_id
            return f"{source}: {body}"
        return body
    if title_wrapper:
        title = f"{title_wrapper}{title}{title_wrapper}"
    return f"{title}\n\n{body}"


def _required_notification_title(notification: Mapping[str, Any]) -> str:
    title = str(notification.get("title", "")).strip()
    if title:
        return title
    app_id = str(notification.get("app_id", "")).strip()
    app_name = str(notification.get("app_name", "")).strip()
    fallback = app_name or app_id
    if not fallback or fallback.casefold() == "default":
        return "Notification"
    return fallback


class ChannelRegistry:
    def __init__(self, config: Mapping[str, Any]) -> None:
        self._channels: dict[str, Channel] = {}
        self.register(WebPushChannel(config))
        self.register(WeComChannel(config))
        self.register(ILinkChannel())
        self.register(TelegramChannel())
        self.register(InboundOnlyChannel("wechat"))

    def register(self, channel: Channel) -> None:
        self._channels[channel.name] = channel

    def get(self, name: str) -> Channel:
        try:
            return self._channels[name]
        except KeyError as exc:
            raise PermanentDeliveryError(f"Unknown notification channel: {name}") from exc

    def ilink(self) -> ILinkChannel:
        channel = self.get("ilink")
        assert isinstance(channel, ILinkChannel)
        return channel

    def telegram(self) -> TelegramChannel:
        channel = self.get("telegram")
        assert isinstance(channel, TelegramChannel)
        return channel

    def public_config(self, config: Mapping[str, Any]) -> dict[str, Any]:
        vapid_public = str(config.get("vapid_public", ""))
        vapid_private = str(config.get("vapid_private", ""))
        wecom_corp_id = str(config.get("wecom_corp_id", ""))
        wecom_corp_secret = str(config.get("wecom_corp_secret", ""))
        return {
            "vapid_public_key": vapid_public,
            "vapid_configured": bool(vapid_public and vapid_private),
            "wecom_configured": bool(wecom_corp_id and wecom_corp_secret and config.get("wecom_agent_id")),
            "ilink_base_url": str(config.get("ilink_base_url", "https://ilinkai.weixin.qq.com")).rstrip("/"),
            "channels": [
                {"name": channel.name, "capabilities": list(channel.capabilities)}
                for channel in self._channels.values()
            ],
        }


class NotificationService:
    RETRY_DELAYS = (30, 120, 600, 3600)

    def __init__(
        self,
        database: Database,
        channels: ChannelRegistry,
        registry: AppRegistry,
    ) -> None:
        self.database = database
        self.channels = channels
        self.registry = registry
        self.runtime_services: Mapping[str, Any] = {
            "notifications": self,
            "database": database,
        }

    def set_runtime_services(self, services: Mapping[str, Any]) -> None:
        self.runtime_services = services

    def ensure_declared_inbound_routes(self) -> None:
        with self.database.reading() as connection:
            rows = connection.execute(
                "SELECT id FROM notification_endpoints WHERE enabled=1"
            ).fetchall()
        for row in rows:
            self._ensure_declared_routes_for_endpoint(str(row["id"]))

    def ensure_quick_endpoints(self) -> int:
        now = int(time.time())
        created = 0
        with self.database.transaction(immediate=True) as connection:
            users = connection.execute("SELECT id FROM users ORDER BY id").fetchall()
            existing = {
                int(row["user_id"])
                for row in connection.execute("SELECT user_id FROM notification_quick_endpoints")
            }
            for user in users:
                user_id = int(user["id"])
                if user_id in existing:
                    continue
                connection.execute(
                    "INSERT INTO notification_quick_endpoints(user_id, token, created_at, updated_at) VALUES (?, ?, ?, ?)",
                    (user_id, self._quick_token(), now, now),
                )
                created += 1
        return created

    def get_quick_endpoint(self, *, user_id: int) -> dict[str, Any]:
        self._ensure_quick_endpoint(user_id)
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT token, created_at, updated_at, last_used_at FROM notification_quick_endpoints WHERE user_id=?",
                (user_id,),
            ).fetchone()
        if row is None:
            raise NotificationNotFound(f"quick endpoint for user {user_id}")
        return {
            "token": row["token"], "path": f"/api/push/{row['token']}",
            "created_at": row["created_at"], "updated_at": row["updated_at"],
            "last_used_at": row["last_used_at"],
        }

    def rotate_quick_endpoint(self, *, user_id: int) -> dict[str, Any]:
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            cursor = connection.execute(
                "UPDATE notification_quick_endpoints SET token=?, updated_at=?, last_used_at=NULL WHERE user_id=?",
                (self._quick_token(), now, user_id),
            )
            if cursor.rowcount == 0:
                connection.execute(
                    "INSERT INTO notification_quick_endpoints(user_id, token, created_at, updated_at) VALUES (?, ?, ?, ?)",
                    (user_id, self._quick_token(), now, now),
                )
        return self.get_quick_endpoint(user_id=user_id)

    def send_quick(
        self, *, token: str, app_id: str, title: str | None, body: str,
        data: Mapping[str, Any] | None = None,
    ) -> dict[str, Any]:
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                "SELECT user_id FROM notification_quick_endpoints WHERE token=?",
                (token,),
            ).fetchone()
            if row is None:
                raise NotificationNotFound("Unknown quick notification endpoint")
            connection.execute(
                "UPDATE notification_quick_endpoints SET last_used_at=? WHERE token=?",
                (int(time.time()), token),
            )
        return self.send(
            user_id=int(row["user_id"]), app_id=app_id,
            title=title, body=body, data=data,
        )

    def send(
        self,
        *,
        user_id: int,
        app_id: str,
        title: str | None,
        body: str,
        data: Mapping[str, Any] | None = None,
    ) -> dict[str, Any]:
        title = title.strip() if isinstance(title, str) else ""
        if title and app_id != "default":
            try:
                display_name = self.registry.get(app_id).display_name
            except KeyError:
                display_name = app_id
            title = f"{display_name}: {title}"
        if len(title) > 300:
            raise NotificationError("title must not exceed 300 characters")
        if not body.strip() or len(body) > 10000:
            raise NotificationError("body must be between 1 and 10000 characters")
        now = int(time.time())
        notification_id = f"mn_{secrets.token_urlsafe(18)}"
        stored_data = dict(data or {})
        with self.database.transaction(immediate=True) as connection:
            connection.execute(
                """
                INSERT INTO notifications(id, user_id, app_id, title, body, data_json, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?)
                """,
                (
                    notification_id, user_id, app_id, title, body,
                    json.dumps(stored_data, ensure_ascii=False, separators=(",", ":")), now,
                ),
            )
            endpoints = connection.execute(
                """
                SELECT e.id FROM notification_endpoints e
                LEFT JOIN notification_endpoint_preferences exact_pref
                  ON exact_pref.user_id = e.user_id
                 AND exact_pref.endpoint_id = e.id
                 AND exact_pref.app_id = ?
                LEFT JOIN notification_endpoint_preferences default_pref
                  ON default_pref.user_id = e.user_id
                 AND default_pref.endpoint_id = e.id
                 AND default_pref.app_id = 'default'
                WHERE e.user_id = ? AND e.enabled = 1
                  AND EXISTS (
                    SELECT 1 FROM json_each(e.capabilities_json) WHERE value = 'outbound'
                  )
                  AND COALESCE(exact_pref.enabled, default_pref.enabled, 1) = 1
                """,
                (app_id, user_id),
            ).fetchall()
            for endpoint in endpoints:
                connection.execute(
                    """
                    INSERT INTO notification_deliveries(
                        id, notification_id, endpoint_id, status, attempt_count,
                        next_attempt_at, created_at, updated_at
                    ) VALUES (?, ?, ?, 'pending', 0, ?, ?, ?)
                    """,
                    (f"md_{secrets.token_urlsafe(18)}", notification_id, endpoint["id"], now, now, now),
                )
        return self.get_notification(user_id=user_id, notification_id=notification_id)

    def list_notifications(self, *, user_id: int, limit: int = 100) -> list[dict[str, Any]]:
        if limit < 1 or limit > 100:
            raise NotificationError("limit must be between 1 and 100")
        with self.database.reading() as connection:
            rows = connection.execute(
                "SELECT * FROM notifications WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?",
                (user_id, limit),
            ).fetchall()
            return [self._notification(connection, row) for row in rows]

    def purge_expired_inbound_receipts(
        self, *, ttl_days: int = 3, now: int | None = None
    ) -> int:
        current_time = int(time.time()) if now is None else now
        cutoff = current_time - ttl_days * 86400
        with self.database.transaction(immediate=True) as connection:
            cursor = connection.execute(
                "DELETE FROM inbound_receipts WHERE received_at < ?", (cutoff,)
            )
            return cursor.rowcount

    def purge_expired_notifications(
        self, *, ttl_days: int = 14, now: int | None = None
    ) -> int:
        current_time = int(time.time()) if now is None else now
        cutoff = current_time - ttl_days * 86400
        with self.database.transaction(immediate=True) as connection:
            cursor = connection.execute(
                "DELETE FROM notifications WHERE created_at < ?", (cutoff,)
            )
            return cursor.rowcount

    def get_notification(self, *, user_id: int, notification_id: str) -> dict[str, Any]:
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT * FROM notifications WHERE id = ? AND user_id = ?",
                (notification_id, user_id),
            ).fetchone()
            if row is None:
                raise NotificationNotFound(notification_id)
            return self._notification(connection, row)

    def list_endpoints(self, *, user_id: int) -> list[dict[str, Any]]:
        with self.database.reading() as connection:
            rows = connection.execute(
                "SELECT * FROM notification_endpoints WHERE user_id = ? ORDER BY created_at DESC",
                (user_id,),
            ).fetchall()
        return [self._endpoint(row) for row in rows]

    def list_delivery_settings(self, *, user_id: int) -> dict[str, Any]:
        endpoints = [
            item for item in self.list_endpoints(user_id=user_id)
            if "outbound" in item["capabilities"]
        ]
        endpoint_ids = {str(item["id"]) for item in endpoints}
        installed = {application.id: application for application in self.registry.all()}
        with self.database.reading() as connection:
            rows = connection.execute(
                """
                SELECT app_id, endpoint_id, enabled
                FROM notification_endpoint_preferences
                WHERE user_id=? ORDER BY app_id, endpoint_id
                """,
                (user_id,),
            ).fetchall()
        preferences: dict[str, dict[str, bool]] = {}
        for row in rows:
            endpoint_id = str(row["endpoint_id"])
            if endpoint_id in endpoint_ids:
                preferences.setdefault(str(row["app_id"]), {})[endpoint_id] = bool(row["enabled"])
        default_preferences = preferences.get("default", {})
        app_ids = {"default", *installed, *preferences}
        sources = []
        for app_id in app_ids:
            exact = preferences.get(app_id, {})
            effective = {
                endpoint_id: exact.get(endpoint_id, default_preferences.get(endpoint_id, True))
                for endpoint_id in endpoint_ids
            }
            application = installed.get(app_id)
            sources.append({
                "app_id": app_id,
                "display_name": (
                    "默认来源" if app_id == "default"
                    else application.display_name if application is not None else app_id
                ),
                "installed": application is not None,
                "configured": bool(exact),
                "deletable": app_id != "default" and application is None,
                "endpoints": effective,
            })
        sources.sort(key=lambda item: (
            item["app_id"] != "default", not item["installed"], item["display_name"].lower()
        ))
        return {
            "endpoints": [
                {
                    "id": item["id"], "channel": item["channel"],
                    "device_name": item["device_name"], "enabled": item["enabled"],
                }
                for item in endpoints
            ],
            "sources": sources,
        }

    def replace_delivery_preferences(
        self, *, user_id: int, app_id: str, endpoints: Mapping[str, Any]
    ) -> dict[str, Any]:
        app_id = self._validate_preference_app_id(app_id)
        if not isinstance(endpoints, Mapping) or not all(
            isinstance(endpoint_id, str) and isinstance(enabled, bool)
            for endpoint_id, enabled in endpoints.items()
        ):
            raise NotificationError("endpoints must map endpoint ids to booleans")
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            rows = connection.execute(
                """
                SELECT id, capabilities_json FROM notification_endpoints
                WHERE user_id=?
                """,
                (user_id,),
            ).fetchall()
            outbound_ids = {
                str(row["id"]) for row in rows
                if "outbound" in json.loads(row["capabilities_json"])
            }
            if not outbound_ids:
                raise NotificationError("register an outbound endpoint before adding a source")
            if set(endpoints) != outbound_ids:
                raise NotificationError("endpoints must include every outbound endpoint")
            connection.execute(
                "DELETE FROM notification_endpoint_preferences WHERE user_id=? AND app_id=?",
                (user_id, app_id),
            )
            connection.executemany(
                """
                INSERT INTO notification_endpoint_preferences(
                    user_id, app_id, endpoint_id, enabled, updated_at
                ) VALUES (?, ?, ?, ?, ?)
                """,
                [
                    (user_id, app_id, endpoint_id, int(bool(enabled)), now)
                    for endpoint_id, enabled in endpoints.items()
                ],
            )
        return next(
            source for source in self.list_delivery_settings(user_id=user_id)["sources"]
            if source["app_id"] == app_id
        )

    def delete_delivery_preferences(self, *, user_id: int, app_id: str) -> None:
        app_id = self._validate_preference_app_id(app_id)
        if app_id == "default":
            raise NotificationError("default preferences cannot be deleted")
        try:
            self.registry.get(app_id)
        except KeyError:
            pass
        else:
            raise NotificationError("installed app preferences cannot be deleted")
        with self.database.transaction() as connection:
            cursor = connection.execute(
                "DELETE FROM notification_endpoint_preferences WHERE user_id=? AND app_id=?",
                (user_id, app_id),
            )
            if cursor.rowcount == 0:
                raise NotificationNotFound(app_id)

    @staticmethod
    def _validate_preference_app_id(app_id: str) -> str:
        app_id = app_id.strip()
        if not app_id or len(app_id) > 120:
            raise NotificationError("app_id must be between 1 and 120 characters")
        return app_id

    def register_endpoint(
        self,
        *,
        user_id: int,
        app_id: str,
        channel: str,
        device_name: str,
        endpoint: Mapping[str, Any],
        channel_instance_id: str = "default",
    ) -> dict[str, Any]:
        driver = self.channels.get(channel)
        if channel == "telegram":
            raise NotificationError("Telegram endpoints are bound through the bot bind flow")
        if not device_name.strip() or len(device_name) > 120:
            raise NotificationError("device_name must be between 1 and 120 characters")
        serialized = json.dumps(dict(endpoint), ensure_ascii=False, separators=(",", ":"))
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            existing = connection.execute(
                """
                SELECT id FROM notification_endpoints
                WHERE user_id = ? AND channel = ? AND endpoint_json = ?
                """,
                (user_id, channel, serialized),
            ).fetchone()
            is_new = existing is None
            endpoint_id = existing["id"] if existing else f"me_{secrets.token_urlsafe(18)}"
            connection.execute(
                """
                INSERT INTO notification_endpoints(
                    id, user_id, app_id, channel, channel_instance_id, device_name,
                    capabilities_json, endpoint_json, enabled, created_at, updated_at
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
                ON CONFLICT(id) DO UPDATE SET
                    app_id=excluded.app_id, channel_instance_id=excluded.channel_instance_id,
                    device_name=excluded.device_name, capabilities_json=excluded.capabilities_json,
                    endpoint_json=excluded.endpoint_json, enabled=1, updated_at=excluded.updated_at
                """,
                (
                    endpoint_id, user_id, app_id, channel, channel_instance_id,
                    device_name.strip(), json.dumps(driver.capabilities), serialized, now, now,
                ),
            )
        if is_new:
            self._ensure_declared_routes_for_endpoint(str(endpoint_id))
        return next(item for item in self.list_endpoints(user_id=user_id) if item["id"] == endpoint_id)

    def _ensure_declared_routes_for_endpoint(self, endpoint_id: str) -> None:
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            endpoint = connection.execute(
                "SELECT capabilities_json FROM notification_endpoints WHERE id=?",
                (endpoint_id,),
            ).fetchone()
            if endpoint is None or "inbound" not in json.loads(endpoint["capabilities_json"]):
                return
            for application in self.registry.all():
                for declaration in application.inbound_routes:
                    if declaration.is_fallback:
                        exists = connection.execute(
                            """
                            SELECT 1 FROM inbound_routes
                            WHERE endpoint_id=? AND is_fallback=1
                            """,
                            (endpoint_id,),
                        ).fetchone()
                    else:
                        exists = connection.execute(
                            """
                            SELECT 1 FROM inbound_routes
                            WHERE endpoint_id=? AND prefix=? AND target_app_id=? AND handler_name=?
                            """,
                            (
                                endpoint_id,
                                declaration.prefix,
                                application.id,
                                declaration.handler_name,
                            ),
                        ).fetchone()
                    if exists is not None:
                        continue
                    connection.execute(
                        """
                        INSERT INTO inbound_routes(
                            id, endpoint_id, prefix, target_app_id, handler_name,
                            strip_prefix, is_fallback, priority, enabled, created_at, updated_at
                        ) VALUES (?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?)
                        """,
                        (
                            f"mr_{secrets.token_urlsafe(18)}",
                            endpoint_id,
                            None if declaration.is_fallback else declaration.prefix,
                            application.id,
                            declaration.handler_name,
                            int(declaration.strip_prefix),
                            int(declaration.is_fallback),
                            now,
                            now,
                        ),
                    )

    def update_endpoint(
        self,
        *,
        user_id: int,
        endpoint_id: str,
        device_name: str | None,
        enabled: bool | None,
        keep_alive: bool | None = None,
    ) -> dict[str, Any]:
        values: list[Any] = []
        assignments: list[str] = []
        if device_name is not None:
            if not device_name.strip() or len(device_name) > 120:
                raise NotificationError("invalid device_name")
            assignments.append("device_name = ?")
            values.append(device_name.strip())
        if enabled is not None:
            assignments.append("enabled = ?")
            values.append(int(enabled))
        if keep_alive is not None:
            assignments.append("keep_alive = ?")
            values.append(int(keep_alive))
        assignments.append("updated_at = ?")
        values.append(int(time.time()))
        values.extend((endpoint_id, user_id))
        with self.database.transaction() as connection:
            cursor = connection.execute(
                f"UPDATE notification_endpoints SET {', '.join(assignments)} WHERE id = ? AND user_id = ?",
                values,
            )
            if cursor.rowcount != 1:
                raise NotificationNotFound(endpoint_id)
        return next(item for item in self.list_endpoints(user_id=user_id) if item["id"] == endpoint_id)

    def delete_endpoint(self, *, user_id: int, endpoint_id: str) -> None:
        with self.database.transaction() as connection:
            cursor = connection.execute(
                "DELETE FROM notification_endpoints WHERE id = ? AND user_id = ?",
                (endpoint_id, user_id),
            )
            if cursor.rowcount != 1:
                raise NotificationNotFound(endpoint_id)

    def claim_delivery(self, *, now: int | None = None) -> dict[str, Any] | None:
        current = int(time.time()) if now is None else now
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                """
                SELECT d.id FROM notification_deliveries d
                JOIN notification_endpoints e ON e.id = d.endpoint_id
                WHERE d.status IN ('pending', 'retrying') AND d.next_attempt_at <= ?
                  AND (d.locked_at IS NULL OR d.locked_at < ?) AND e.enabled = 1
                ORDER BY d.next_attempt_at, d.created_at LIMIT 1
                """,
                (current, current - 300),
            ).fetchone()
            if row is None:
                return None
            connection.execute(
                "UPDATE notification_deliveries SET status='sending', locked_at=?, updated_at=? WHERE id=?",
                (current, current, row["id"]),
            )
            full = connection.execute(
                """
                SELECT d.*, e.channel, e.endpoint_json, e.user_id,
                       n.app_id, n.title, n.body, n.data_json
                FROM notification_deliveries d
                JOIN notification_endpoints e ON e.id=d.endpoint_id
                JOIN notifications n ON n.id=d.notification_id WHERE d.id=?
                """,
                (row["id"],),
            ).fetchone()
        return dict(full) if full else None

    def deliver_claimed(self, delivery: Mapping[str, Any]) -> None:
        notification = {
            "id": delivery["notification_id"], "app_id": delivery["app_id"],
            "title": delivery["title"], "body": delivery["body"],
            "data": json.loads(delivery["data_json"]),
        }
        app_id = str(delivery["app_id"])
        if app_id == "default":
            notification["app_name"] = "Notification"
        else:
            try:
                notification["app_name"] = self.registry.get(app_id).display_name
            except KeyError:
                notification["app_name"] = app_id
        endpoint = json.loads(delivery["endpoint_json"])
        try:
            result = self.channels.get(str(delivery["channel"])).deliver(endpoint, notification)
        except PermanentDeliveryError as exc:
            self._finish_delivery(delivery, error=str(exc), permanent=True)
            return
        except Exception as exc:
            self._finish_delivery(delivery, error=str(exc), permanent=False)
            return
        now = int(time.time())
        with self.database.transaction() as connection:
            connection.execute(
                """
                UPDATE notification_deliveries SET status='delivered', attempt_count=attempt_count+1,
                    locked_at=NULL, next_attempt_at=NULL, provider_message_id=?,
                    provider_response_json=?, last_error=NULL, delivered_at=?, updated_at=? WHERE id=?
                """,
                (
                    result.provider_message_id,
                    json.dumps(dict(result.response or {}), ensure_ascii=False),
                    now, now, delivery["id"],
                ),
            )
            connection.execute(
                "UPDATE notification_endpoints SET last_success_at=?, updated_at=? WHERE id=?",
                (now, now, delivery["endpoint_id"]),
            )

    def create_route(
        self, *, user_id: int, endpoint_id: str, prefix: str | None,
        target_app_id: str, handler_name: str, strip_prefix: bool, is_fallback: bool,
    ) -> dict[str, Any]:
        if not is_fallback and (prefix is None or not prefix):
            raise NotificationError("A non-fallback inbound route requires a prefix")
        application = self.registry.get(target_app_id)
        if handler_name not in application.inbound_handlers:
            raise NotificationError("Unknown inbound handler")
        now = int(time.time())
        route_id = f"mr_{secrets.token_urlsafe(18)}"
        with self.database.transaction() as connection:
            endpoint = connection.execute(
                "SELECT capabilities_json FROM notification_endpoints WHERE id=? AND user_id=?",
                (endpoint_id, user_id),
            ).fetchone()
            if endpoint is None:
                raise NotificationNotFound(endpoint_id)
            if "inbound" not in json.loads(endpoint["capabilities_json"]):
                raise NotificationError("Endpoint does not support inbound messages")
            if is_fallback:
                duplicate = connection.execute(
                    "SELECT 1 FROM inbound_routes WHERE endpoint_id=? AND is_fallback=1",
                    (endpoint_id,),
                ).fetchone()
                if duplicate is not None:
                    raise NotificationError("This channel already has a fallback route")
            else:
                duplicate = connection.execute(
                    "SELECT 1 FROM inbound_routes WHERE endpoint_id=? AND is_fallback=0 AND prefix=?",
                    (endpoint_id, prefix),
                ).fetchone()
                if duplicate is not None:
                    raise NotificationError(f"A route with prefix {prefix!r} already exists")
            connection.execute(
                """
                INSERT INTO inbound_routes(id, endpoint_id, prefix, target_app_id, handler_name,
                    strip_prefix, is_fallback, priority, enabled, created_at, updated_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, 0, 1, ?, ?)
                """,
                (route_id, endpoint_id, None if is_fallback else prefix, target_app_id,
                 handler_name, int(strip_prefix), int(is_fallback), now, now),
            )
        return next(
            route for route in self.list_routes(user_id=user_id, endpoint_id=endpoint_id)
            if route["id"] == route_id
        )

    def list_routes(self, *, user_id: int, endpoint_id: str) -> list[dict[str, Any]]:
        with self.database.reading() as connection:
            rows = connection.execute(
                """
                SELECT r.* FROM inbound_routes r JOIN notification_endpoints e ON e.id=r.endpoint_id
                WHERE r.endpoint_id=? AND e.user_id=? ORDER BY r.is_fallback, length(r.prefix) DESC, r.priority DESC
                """,
                (endpoint_id, user_id),
            ).fetchall()
        return [dict(row) for row in rows]

    def update_route(
        self, *, user_id: int, route_id: str, prefix: str | None = None,
        target_app_id: str | None = None, handler_name: str | None = None,
        strip_prefix: bool | None = None, enabled: bool | None = None,
    ) -> dict[str, Any]:
        with self.database.reading() as connection:
            row = connection.execute(
                """
                SELECT r.*, e.user_id FROM inbound_routes r
                JOIN notification_endpoints e ON e.id=r.endpoint_id
                WHERE r.id=? AND e.user_id=?
                """,
                (route_id, user_id),
            ).fetchone()
        if row is None:
            raise NotificationNotFound(route_id)
        next_app = target_app_id or row["target_app_id"]
        next_handler = handler_name or row["handler_name"]
        if next_handler not in self.registry.get(next_app).inbound_handlers:
            raise NotificationError("Unknown inbound handler")
        assignments = ["target_app_id=?", "handler_name=?", "updated_at=?"]
        values: list[Any] = [next_app, next_handler, int(time.time())]
        if prefix is not None and not row["is_fallback"]:
            assignments.append("prefix=?"); values.append(prefix)
        if strip_prefix is not None:
            assignments.append("strip_prefix=?"); values.append(int(strip_prefix))
        if enabled is not None:
            assignments.append("enabled=?"); values.append(int(enabled))
        values.append(route_id)
        with self.database.transaction() as connection:
            connection.execute(f"UPDATE inbound_routes SET {', '.join(assignments)} WHERE id=?", values)
        return next(route for route in self.list_routes(user_id=user_id, endpoint_id=row["endpoint_id"]) if route["id"] == route_id)

    def delete_route(self, *, user_id: int, route_id: str) -> None:
        with self.database.transaction() as connection:
            cursor = connection.execute(
                """
                DELETE FROM inbound_routes WHERE id=? AND endpoint_id IN
                    (SELECT id FROM notification_endpoints WHERE user_id=?)
                """,
                (route_id, user_id),
            )
            if cursor.rowcount != 1:
                raise NotificationNotFound(route_id)

    def dispatch_inbound(
        self, *, endpoint_id: str, channel: str, external_message_id: str,
        text: str, sender_id: str | None = None, raw: Mapping[str, Any] | None = None,
        extra_reply: Any = None,
    ) -> Any:
        with self.database.transaction(immediate=True) as connection:
            endpoint = connection.execute(
                "SELECT * FROM notification_endpoints WHERE id=? AND enabled=1",
                (endpoint_id,),
            ).fetchone()
            if endpoint is None:
                raise NotificationNotFound(endpoint_id)
            duplicate = connection.execute(
                "SELECT status FROM inbound_receipts WHERE channel=? AND endpoint_id=? AND external_message_id=?",
                (channel, endpoint_id, external_message_id),
            ).fetchone()
            if duplicate is not None:
                return None
            routes = connection.execute(
                "SELECT * FROM inbound_routes WHERE endpoint_id=? AND enabled=1 ORDER BY is_fallback, length(prefix) DESC, priority DESC",
                (endpoint_id,),
            ).fetchall()
            route = next((row for row in routes if not row["is_fallback"] and text.startswith(row["prefix"] or "")), None)
            route = route or next((row for row in routes if row["is_fallback"]), None)
            receipt_id = f"mi_{secrets.token_urlsafe(18)}"
            connection.execute(
                "INSERT INTO inbound_receipts(id, channel, endpoint_id, external_message_id, received_at, route_id, status) VALUES (?, ?, ?, ?, ?, ?, ?)",
                (receipt_id, channel, endpoint_id, external_message_id, int(time.time()), route["id"] if route else None, "routing" if route else "unrouted"),
            )
        if route is None:
            return None
        routed_text = text
        if route["strip_prefix"] and route["prefix"]:
            routed_text = text[len(route["prefix"]):]
        try:
            app = self.registry.get(route["target_app_id"])
            handler = app.inbound_handlers[route["handler_name"]]
        except KeyError as exc:
            with self.database.transaction() as connection:
                connection.execute(
                    "UPDATE inbound_receipts SET status='failed', error=? WHERE id=?",
                    (f"stale route ({exc})", receipt_id),
                )
            return None
        try:
            result = handler(
                InboundContext(
                    app_id=app.id, user_id=int(endpoint["user_id"]), endpoint_id=endpoint_id,
                    services=self.runtime_services, extra_reply=extra_reply,
                ),
                InboundMessage(
                    text=routed_text, channel=channel, endpoint_id=endpoint_id,
                    sender_id=sender_id, external_message_id=external_message_id, raw=raw or {},
                ),
            )
        except Exception as exc:
            with self.database.transaction() as connection:
                connection.execute("UPDATE inbound_receipts SET status='failed', error=? WHERE id=?", (str(exc), receipt_id))
            raise
        with self.database.transaction() as connection:
            connection.execute("UPDATE inbound_receipts SET status='handled' WHERE id=?", (receipt_id,))
        return result

    def _finish_delivery(self, delivery: Mapping[str, Any], *, error: str, permanent: bool) -> None:
        now = int(time.time())
        attempts = int(delivery["attempt_count"]) + 1
        exhausted = attempts > len(self.RETRY_DELAYS)
        status = "failed" if permanent or exhausted else "retrying"
        next_attempt = None if status == "failed" else now + self.RETRY_DELAYS[attempts - 1]
        with self.database.transaction() as connection:
            connection.execute(
                """
                UPDATE notification_deliveries SET status=?, attempt_count=?, next_attempt_at=?,
                    locked_at=NULL, last_error=?, updated_at=? WHERE id=?
                """,
                (status, attempts, next_attempt, error[:2000], now, delivery["id"]),
            )
            connection.execute(
                "UPDATE notification_endpoints SET last_failure_at=?, updated_at=? WHERE id=?",
                (now, now, delivery["endpoint_id"]),
            )
            if permanent:
                connection.execute("UPDATE notification_endpoints SET enabled=0 WHERE id=?", (delivery["endpoint_id"],))

    @staticmethod
    def _notification(connection: Any, row: Any) -> dict[str, Any]:
        deliveries = connection.execute(
            """
            SELECT d.*, e.channel, e.device_name FROM notification_deliveries d
            JOIN notification_endpoints e ON e.id=d.endpoint_id
            WHERE d.notification_id=? ORDER BY d.created_at
            """,
            (row["id"],),
        ).fetchall()
        return {
            "id": row["id"], "user_id": row["user_id"], "app_id": row["app_id"],
            "title": row["title"], "body": row["body"],
            "data": json.loads(row["data_json"]),
            "created_at": row["created_at"], "deliveries": [dict(item) for item in deliveries],
        }

    @staticmethod
    def _endpoint(row: Any) -> dict[str, Any]:
        endpoint = json.loads(row["endpoint_json"])
        if row["channel"] == "ilink" and isinstance(endpoint, dict) and endpoint.get("token"):
            endpoint = {**endpoint, "token": "••••••••"}
        if row["channel"] == "telegram" and isinstance(endpoint, dict) and endpoint.get("bot_token"):
            endpoint = {**endpoint, "bot_token": "••••••••"}
        return {
            "id": row["id"], "user_id": row["user_id"], "app_id": row["app_id"],
            "channel": row["channel"], "channel_instance_id": row["channel_instance_id"],
            "device_name": row["device_name"], "capabilities": json.loads(row["capabilities_json"]),
            "endpoint": endpoint, "enabled": bool(row["enabled"]),
            "keep_alive": bool(row["keep_alive"]),
            "created_at": row["created_at"], "updated_at": row["updated_at"],
            "last_success_at": row["last_success_at"], "last_failure_at": row["last_failure_at"],
        }

    def _ensure_quick_endpoint(self, user_id: int) -> None:
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            connection.execute(
                "INSERT OR IGNORE INTO notification_quick_endpoints(user_id, token, created_at, updated_at) VALUES (?, ?, ?, ?)",
                (user_id, self._quick_token(), now, now),
            )

    @staticmethod
    def _quick_token() -> str:
        return f"mqp_{secrets.token_urlsafe(24)}"
