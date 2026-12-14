from __future__ import annotations

import base64
import json
import logging
import os
import secrets
import threading
import time
import uuid
from dataclasses import dataclass
from datetime import datetime, timedelta
from typing import Any, Mapping
from urllib.parse import quote

import requests

from moe_services.db import Database
from moe_services.notifications import INBOUND_FAILED_REPLY, ILinkChannel, NotificationService

DEFAULT_ILINK_BASE_URL = "https://ilinkai.weixin.qq.com"

# Keep-alive tuning. A conversation context expires server-side roughly 24h
# after the last inbound message, so a renewal prompt is sent ~2h early. The
# prompt is deferred outside quiet hours; a safe hour is picked otherwise.
ILINK_CONTEXT_TTL_H = 24
ILINK_RENEW_BEFORE_H = 2
ILINK_QUIET_START = 23
ILINK_QUIET_END = 8
ILINK_SAFE_RENEWAL_HOUR = 21
ILINK_POLL_WAIT_SECONDS = 600


@dataclass(frozen=True, slots=True)
class ILinkBot:
    bot_user_id: str
    token: str
    base_url: str
    account_id: str
    user_id: int
    endpoint_id: str
    device_name: str
    keep_alive: bool


def fetch_ilink_qr(base_url: str) -> dict[str, str]:
    response = requests.get(
        f"{base_url.rstrip('/')}/ilink/bot/get_bot_qrcode?bot_type=3", timeout=20
    )
    response.raise_for_status()
    result = response.json()
    qrcode = result.get("qrcode")
    image = result.get("qrcode_img_content")
    if not isinstance(qrcode, str) or not qrcode or not isinstance(image, str) or not image:
        raise RuntimeError("iLink QR API returned an invalid payload")
    return {"qrcode": qrcode, "qrcode_img_content": image}


def poll_ilink_qr(base_url: str, qrcode: str) -> dict[str, str]:
    response = requests.get(
        f"{base_url.rstrip('/')}/ilink/bot/get_qrcode_status?qrcode={quote(qrcode, safe='')}",
        headers={"iLink-App-ClientVersion": "1"},
        timeout=20,
    )
    response.raise_for_status()
    result = response.json()
    status = str(result.get("status", ""))
    payload: dict[str, str] = {"status": status}
    if status == "confirmed":
        token = result.get("bot_token")
        bot_id = result.get("ilink_bot_id")
        user_id = result.get("ilink_user_id")
        if not isinstance(token, str) or not isinstance(bot_id, str) or not isinstance(user_id, str):
            raise RuntimeError("iLink QR login confirmed but bot credentials are missing")
        payload.update(
            {
                "bot_token": token,
                "ilink_bot_id": bot_id,
                "ilink_user_id": user_id,
                "base_url": str(result.get("baseurl") or base_url),
            }
        )
    return payload


class ILinkRuntime:
    def __init__(
        self,
        database: Database,
        notifications: NotificationService,
        channel: ILinkChannel,
    ) -> None:
        self.database = database
        self.notifications = notifications
        self.channel = channel
        self._stop = threading.Event()
        self._bots: dict[str, ILinkBot] = {}
        self._contexts: dict[str, tuple[str, str]] = {}
        self._msg_cache: dict[str, list[str]] = {}
        self._last_message_at: dict[str, float] = {}
        self._renewal_sent: set[str] = set()
        self._threads: dict[str, threading.Thread] = {}
        self._stop_events: dict[str, threading.Event] = {}
        self._keepalive_thread: threading.Thread | None = None
        self._started = False
        self._lock = threading.Lock()

    def start(self) -> None:
        self.channel.bind_sender(self.send)
        with self.database.reading() as connection:
            rows = connection.execute(
                "SELECT * FROM notification_endpoints WHERE channel = 'ilink'"
            ).fetchall()
        for row in rows:
            try:
                endpoint = json.loads(row["endpoint_json"])
                self.add_bot(
                    str(endpoint.get("bot_user_id", "")),
                    token=str(endpoint.get("token", "")),
                    base_url=str(endpoint.get("base_url", DEFAULT_ILINK_BASE_URL)),
                    account_id=str(endpoint.get("account_id", "")),
                    user_id=int(row["user_id"]),
                    device_name=row["device_name"],
                    keep_alive=bool(row["keep_alive"]),
                    enabled=bool(row["enabled"]),
                )
            except Exception:
                logging.exception("Could not initialize iLink bot for endpoint %s", row["id"])
        self._started = True
        self._keepalive_thread = threading.Thread(
            name="moengine-ilink-keepalive", daemon=True, target=self._keepalive_loop
        )
        self._keepalive_thread.start()

    def stop(self, timeout: float = 2.0) -> None:
        self._stop.set()
        if self._keepalive_thread is not None:
            self._keepalive_thread.join(timeout=timeout)
            self._keepalive_thread = None
        for event in self._stop_events.values():
            event.set()
        for thread in self._threads.values():
            thread.join(timeout=timeout)
        self._threads.clear()
        self._stop_events.clear()
        with self._lock:
            self._bots.clear()
            self._contexts.clear()
            self._msg_cache.clear()
            self._last_message_at.clear()
            self._renewal_sent.clear()

    def add_bot(
        self,
        bot_user_id: str,
        *,
        token: str,
        base_url: str,
        account_id: str,
        user_id: int,
        device_name: str,
        keep_alive: bool,
        enabled: bool = True,
    ) -> tuple[str, bool]:
        if not bot_user_id or not token:
            raise RuntimeError("iLink bot_user_id and token are required")
        endpoint_id, created = self._ensure_endpoint(
            bot_user_id,
            token=token,
            base_url=base_url,
            account_id=account_id,
            user_id=user_id,
            device_name=device_name,
            keep_alive=keep_alive,
            enabled=enabled,
        )
        self.remove_bot(bot_user_id, stop_thread=True)
        bot = ILinkBot(
            bot_user_id=bot_user_id,
            token=token,
            base_url=base_url.rstrip("/") or DEFAULT_ILINK_BASE_URL,
            account_id=account_id,
            user_id=user_id,
            endpoint_id=endpoint_id,
            device_name=device_name,
            keep_alive=keep_alive,
        )
        with self._lock:
            self._bots[bot_user_id] = bot
            self._contexts.pop(bot_user_id, None)
            self._msg_cache.pop(bot_user_id, None)
            self._last_message_at.pop(bot_user_id, None)
            self._renewal_sent.discard(bot_user_id)
        if self._started and enabled:
            self._start_poll_thread(bot)
        return endpoint_id, created

    def remove_bot(self, bot_user_id: str, *, stop_thread: bool = True) -> None:
        if stop_thread:
            event = self._stop_events.pop(bot_user_id, None)
            if event is not None:
                event.set()
                thread = self._threads.pop(bot_user_id, None)
                if thread is not None:
                    thread.join(timeout=2.0)
        with self._lock:
            self._bots.pop(bot_user_id, None)
            self._contexts.pop(bot_user_id, None)
            self._msg_cache.pop(bot_user_id, None)
            self._last_message_at.pop(bot_user_id, None)
            self._renewal_sent.discard(bot_user_id)

    def send(self, bot_user_id: str, text: str) -> dict[str, Any]:
        bot = self._bots.get(str(bot_user_id))
        if bot is None:
            raise RuntimeError(f"Unknown iLink bot: {bot_user_id}")
        with self._lock:
            context = self._contexts.get(bot.bot_user_id)
        if context is None:
            if bot.keep_alive:
                with self._lock:
                    self._msg_cache.setdefault(bot.bot_user_id, []).append(text)
                return {"cached": True}
            return {"dropped": True}
        recipient, context_token = context
        result: dict[str, Any] = {}
        for offset in range(0, len(text), 2000):
            result = _post(bot.token, bot.base_url, "/ilink/bot/sendmessage", {
                "msg": {
                    "from_user_id": "", "to_user_id": recipient,
                    "client_id": str(uuid.uuid4()), "message_type": 2,
                    "message_state": 2, "context_token": context_token,
                    "item_list": [{"type": 1, "text_item": {"text": text[offset:offset + 2000]}}],
                },
                "base_info": {"channel_version": "1.0.0"},
            }, timeout=20)
        return result

    def _ensure_endpoint(
        self,
        bot_user_id: str,
        *,
        token: str,
        base_url: str,
        account_id: str,
        user_id: int,
        device_name: str,
        keep_alive: bool,
        enabled: bool,
    ) -> tuple[str, bool]:
        now = int(time.time())
        endpoint_json = json.dumps(
            {
                "bot_user_id": bot_user_id,
                "token": token,
                "base_url": base_url,
                "account_id": account_id,
            },
            separators=(",", ":"),
        )
        with self.database.transaction() as connection:
            row = connection.execute(
                """
                SELECT id FROM notification_endpoints
                WHERE user_id = ? AND channel = 'ilink' AND channel_instance_id = ?
                """,
                (user_id, bot_user_id),
            ).fetchone()
            if row is not None:
                connection.execute(
                    """
                    UPDATE notification_endpoints SET endpoint_json = ?, device_name = ?,
                        keep_alive = ?, enabled = ?, updated_at = ? WHERE id = ?
                    """,
                    (endpoint_json, device_name, int(keep_alive), int(enabled), now, row["id"]),
                )
                return str(row["id"]), False
            endpoint_id = f"me_{secrets.token_urlsafe(18)}"
            connection.execute(
                """
                INSERT INTO notification_endpoints(
                    id, user_id, app_id, channel, channel_instance_id, device_name,
                    capabilities_json, endpoint_json, enabled, keep_alive, created_at, updated_at
                ) VALUES (?, ?, 'moengine-console', 'ilink', ?, ?, '["outbound","inbound"]', ?, ?, ?, ?, ?)
                """,
                (endpoint_id, user_id, bot_user_id, device_name, endpoint_json,
                 int(enabled), int(keep_alive), now, now),
            )
            return endpoint_id, True

    def _start_poll_thread(self, bot: ILinkBot) -> None:
        stop = threading.Event()
        thread = threading.Thread(
            name=f"moengine-ilink-{bot.bot_user_id}",
            daemon=True,
            target=self._poll_loop,
            args=(bot, stop),
        )
        self._stop_events[bot.bot_user_id] = stop
        self._threads[bot.bot_user_id] = thread
        thread.start()

    def _poll_loop(self, bot: ILinkBot, stop: threading.Event) -> None:
        cursor = ""
        delay = 1.0
        while not stop.is_set() and not self._stop.is_set():
            try:
                result = _post(bot.token, bot.base_url, "/ilink/bot/getupdates", {
                    "get_updates_buf": cursor,
                    "base_info": {"channel_version": "1.0.0"},
                }, timeout=45)
                cursor = str(result.get("get_updates_buf") or cursor)
                delay = 1.0
                for message in result.get("msgs", []):
                    if not isinstance(message, dict) or int(message.get("message_type", 0)) != 1:
                        continue
                    sender = str(message.get("from_user_id", ""))
                    context = str(message.get("context_token", ""))
                    if sender and context:
                        with self._lock:
                            self._contexts[bot.bot_user_id] = (sender, context)
                        self._last_message_at[bot.bot_user_id] = time.time()
                        self._renewal_sent.discard(bot.bot_user_id)
                    text = "".join(
                        str(item.get("text_item", {}).get("text", ""))
                        for item in message.get("item_list", []) if isinstance(item, dict)
                    )
                    if bot.keep_alive and text.strip() in {"1", ".", "。"}:
                        with self._lock:
                            cached = self._msg_cache.pop(bot.bot_user_id, None)
                        if cached:
                            reply = f"有 {len(cached)} 条未即时送达的提醒\n\n" + "\n".join(cached)
                        else:
                            reply = "续期成功，暂无未送达的提醒"
                        try:
                            self.send(bot.bot_user_id, reply)
                        except Exception:
                            logging.exception("iLink keep-alive reply failed for %s", bot.bot_user_id)
                        continue
                    message_id = str(message.get("message_id") or message.get("client_id") or secrets.token_urlsafe(12))
                    try:
                        result = self.notifications.dispatch_inbound(
                            endpoint_id=bot.endpoint_id, channel="ilink", external_message_id=message_id,
                            text=text, sender_id=sender, raw=message
                        )
                    except Exception:
                        # 一条消息处理失败不影响同一批的其他消息。
                        logging.exception("iLink inbound dispatch failed for %s", bot.bot_user_id)
                        result = INBOUND_FAILED_REPLY
                    if isinstance(result, str) and result:
                        self.send(bot.bot_user_id, result)
            except Exception:
                if not stop.is_set() and not self._stop.is_set():
                    logging.exception("iLink poll failed for %s", bot.bot_user_id)
                stop.wait(delay)
                delay = min(delay * 2, 30.0)

    def _keepalive_loop(self) -> None:
        while not self._stop.is_set():
            if self._stop.wait(ILINK_POLL_WAIT_SECONDS):
                return
            now = datetime.now()
            for bot in list(self._bots.values()):
                if not bot.keep_alive:
                    continue
                if bot.bot_user_id in self._renewal_sent:
                    continue
                last = self._last_message_at.get(bot.bot_user_id)
                if last is None or now < _renewal_time(last):
                    continue
                try:
                    result = self.send(bot.bot_user_id, "iLink 会话即将过期，请回复 1 续期")
                    if not result.get("cached"):
                        self._renewal_sent.add(bot.bot_user_id)
                except Exception:
                    logging.exception("iLink keep-alive prompt failed for %s", bot.bot_user_id)


def _renewal_time(last_ts: float) -> datetime:
    expiry = datetime.fromtimestamp(last_ts) + timedelta(hours=ILINK_CONTEXT_TTL_H)
    renewal = expiry - timedelta(hours=ILINK_RENEW_BEFORE_H)
    if renewal.hour >= ILINK_QUIET_START or renewal.hour < ILINK_QUIET_END:
        if renewal.hour >= ILINK_QUIET_START:
            return renewal.replace(hour=ILINK_SAFE_RENEWAL_HOUR, minute=0, second=0, microsecond=0)
        return (renewal - timedelta(days=1)).replace(
            hour=ILINK_SAFE_RENEWAL_HOUR, minute=0, second=0, microsecond=0
        )
    return renewal


def _post(
    token: str, base_url: str, path: str, body: Mapping[str, Any], timeout: int
) -> dict[str, Any]:
    if not token:
        raise RuntimeError("iLink token is missing")
    uin = base64.b64encode(str(int.from_bytes(os.urandom(4), "big")).encode()).decode()
    response = requests.post(
        base_url.rstrip("/") + path,
        json=body,
        timeout=timeout,
        headers={
            "AuthorizationType": "ilink_bot_token",
            "Authorization": f"Bearer {token}",
            "X-WECHAT-UIN": uin,
            "Content-Type": "application/json",
        },
    )
    response.raise_for_status()
    result = response.json()
    if int(result.get("ret", 0)) != 0:
        raise RuntimeError(str(result.get("errmsg") or result))
    return result
