from __future__ import annotations

import base64
import json
import logging
import os
import secrets
import threading
import time
import uuid
from typing import Any, Mapping

import requests

from server.db import Database
from server.notifications import ILinkChannel, NotificationService


class ILinkRuntime:
    def __init__(
        self, config: Mapping[str, Any], database: Database,
        notifications: NotificationService, channel: ILinkChannel,
    ) -> None:
        bots = config.get("ilink_bots", {})
        self.bots = dict(bots) if isinstance(bots, dict) else {}
        self.database = database
        self.notifications = notifications
        self.channel = channel
        self._stop = threading.Event()
        self._threads: list[threading.Thread] = []
        self._contexts: dict[str, tuple[str, str]] = {}
        self._lock = threading.Lock()

    def start(self) -> None:
        self.channel.bind_sender(self.send)
        for bot_user_id, config in self.bots.items():
            if not isinstance(config, dict):
                continue
            try:
                endpoint_id = self._ensure_endpoint(str(bot_user_id), config)
                self.notifications.ensure_declared_inbound_routes()
            except Exception:
                logging.exception("Could not initialize iLink bot %s", bot_user_id)
                continue
            thread = threading.Thread(
                name=f"moengine-ilink-{bot_user_id}", daemon=True,
                target=self._poll_loop, args=(str(bot_user_id), endpoint_id, config),
            )
            thread.start(); self._threads.append(thread)

    def stop(self, timeout: float = 2.0) -> None:
        self._stop.set()
        for thread in self._threads: thread.join(timeout=timeout)
        self._threads.clear()

    def send(self, bot_user_id: str, text: str) -> dict[str, Any]:
        config = self.bots.get(bot_user_id)
        if not isinstance(config, dict):
            raise RuntimeError(f"Unknown iLink bot: {bot_user_id}")
        with self._lock:
            context = self._contexts.get(bot_user_id)
        if context is None:
            raise RuntimeError("No active iLink conversation context")
        recipient, context_token = context
        result: dict[str, Any] = {}
        for offset in range(0, len(text), 2000):
            result = self._post(config, "/ilink/bot/sendmessage", {
                "msg": {
                    "from_user_id": "", "to_user_id": recipient,
                    "client_id": str(uuid.uuid4()), "message_type": 2,
                    "message_state": 2, "context_token": context_token,
                    "item_list": [{"type": 1, "text_item": {"text": text[offset:offset+2000]}}],
                },
                "base_info": {"channel_version": "1.0.0"},
            }, timeout=20)
        return result

    def _poll_loop(self, bot_user_id: str, endpoint_id: str, config: Mapping[str, Any]) -> None:
        cursor = ""; delay = 1.0
        while not self._stop.is_set():
            try:
                result = self._post(config, "/ilink/bot/getupdates", {
                    "get_updates_buf": cursor, "base_info": {"channel_version": "1.0.0"},
                }, timeout=45)
                cursor = str(result.get("get_updates_buf") or cursor); delay = 1.0
                for message in result.get("msgs", []):
                    if not isinstance(message, dict) or int(message.get("message_type", 0)) != 1:
                        continue
                    sender = str(message.get("from_user_id", ""))
                    context = str(message.get("context_token", ""))
                    if sender and context:
                        with self._lock: self._contexts[bot_user_id] = (sender, context)
                    text = "".join(
                        str(item.get("text_item", {}).get("text", ""))
                        for item in message.get("item_list", []) if isinstance(item, dict)
                    )
                    message_id = str(message.get("message_id") or message.get("client_id") or secrets.token_urlsafe(12))
                    self.notifications.dispatch_inbound(
                        endpoint_id=endpoint_id, channel="ilink", external_message_id=message_id,
                        text=text, sender_id=sender, raw=message,
                        reply=lambda reply_text, bid=bot_user_id: self.send(bid, reply_text),
                    )
            except Exception:
                if not self._stop.is_set(): logging.exception("iLink poll failed for %s", bot_user_id)
                self._stop.wait(delay); delay = min(delay * 2, 30.0)

    def _ensure_endpoint(self, bot_user_id: str, config: Mapping[str, Any]) -> str:
        user_id = int(config["user_id"]); now = int(time.time())
        endpoint_json = json.dumps({"bot_user_id": bot_user_id}, separators=(",", ":"))
        with self.database.transaction() as connection:
            row = connection.execute(
                "SELECT id FROM notification_endpoints WHERE user_id=? AND channel='ilink' AND channel_instance_id=?",
                (user_id, bot_user_id),
            ).fetchone()
            if row: return str(row["id"])
            endpoint_id = f"me_{secrets.token_urlsafe(18)}"
            connection.execute(
                """
                INSERT INTO notification_endpoints(id,user_id,app_id,channel,channel_instance_id,
                    device_name,capabilities_json,endpoint_json,enabled,created_at,updated_at)
                VALUES (?,?,'moengine-console','ilink',?,?,'["outbound","inbound"]',?,1,?,?)
                """,
                (endpoint_id, user_id, bot_user_id, str(config.get("device_name", "微信 iLink")), endpoint_json, now, now),
            )
            return endpoint_id

    @staticmethod
    def _post(config: Mapping[str, Any], path: str, body: Mapping[str, Any], timeout: int) -> dict[str, Any]:
        token = str(config.get("token", "")); base_url = str(config.get("base_url", "https://ilinkai.weixin.qq.com")).rstrip("/")
        if not token: raise RuntimeError("iLink token is missing")
        uin = base64.b64encode(str(int.from_bytes(os.urandom(4), "big")).encode()).decode()
        response = requests.post(base_url + path, json=body, timeout=timeout, headers={
            "AuthorizationType": "ilink_bot_token", "Authorization": f"Bearer {token}",
            "X-WECHAT-UIN": uin, "Content-Type": "application/json",
        })
        response.raise_for_status(); result = response.json()
        if int(result.get("ret", 0)) != 0: raise RuntimeError(str(result.get("errmsg") or result))
        return result
