from __future__ import annotations

import json
import logging
import secrets
import threading
import time
from typing import Any, Mapping

import requests

from moe_services.db import Database
from moe_services.notifications import INBOUND_FAILED_REPLY, NotificationService, TelegramChannel

DEFAULT_TELEGRAM_API_BASE = "https://api.telegram.org"
BIND_CODE_TTL_SECONDS = 15 * 60
BIND_CODE_DIGITS = 6
MAX_MESSAGE_LENGTH = 4096
POLL_SWEEP_SECONDS = 60
POLL_UPDATE_TIMEOUT = 50


class TokenRuntime:
    """Runtime state for a single Telegram bot token.

    One poll thread is shared by every user bound to the same bot, so a bot
    token can serve several MoEngine accounts at once (e.g. friends reusing a
    token). ``(bot_token, user_id)`` still uniquely identifies an endpoint.
    """

    __slots__ = (
        "token", "username", "thread", "stop_event",
        "bound_users", "chat_ids", "pending_binds",
    )

    def __init__(self, token: str, username: str) -> None:
        self.token = token
        self.username = username
        self.thread: threading.Thread | None = None
        self.stop_event: threading.Event | None = None
        self.bound_users: set[int] = set()
        self.chat_ids: dict[int, int] = {}
        self.pending_binds: dict[str, dict[str, Any]] = {}

    def is_polling(self) -> bool:
        return self.thread is not None and self.thread.is_alive()

    def should_poll(self) -> bool:
        return bool(self.bound_users) or bool(self.pending_binds)

    def user_id_for_chat(self, chat_id: int) -> int | None:
        for user_id, bound_chat in self.chat_ids.items():
            if bound_chat == chat_id:
                return user_id
        return None


class TelegramRuntime:
    def __init__(
        self,
        database: Database,
        notifications: NotificationService,
        channel: TelegramChannel,
        api_base: str = DEFAULT_TELEGRAM_API_BASE,
    ) -> None:
        self.database = database
        self.notifications = notifications
        self.channel = channel
        self.api_base = api_base.rstrip("/")
        self._bots: dict[str, TokenRuntime] = {}
        self._lock = threading.Lock()
        self._stop = threading.Event()
        self._sweep_thread: threading.Thread | None = None
        self._started = False

    def start(self) -> None:
        self.channel.bind_sender(self.send)
        with self.database.reading() as connection:
            rows = connection.execute(
                "SELECT * FROM notification_endpoints WHERE channel = 'telegram'"
            ).fetchall()
        for row in rows:
            try:
                endpoint = json.loads(row["endpoint_json"])
                token = str(endpoint.get("bot_token", ""))
                if not token:
                    continue
                runtime = self._token_runtime(
                    token, username=str(endpoint.get("bot_username", ""))
                )
                user_id = int(row["user_id"])
                chat_id = endpoint.get("chat_id")
                with self._lock:
                    runtime.bound_users.add(user_id)
                    if isinstance(chat_id, int):
                        runtime.chat_ids[user_id] = chat_id
                if bool(row["enabled"]):
                    self._start_poll_thread(runtime)
            except Exception:
                logging.exception("Could not initialize Telegram bot for endpoint %s", row["id"])
        self._started = True
        self._sweep_thread = threading.Thread(
            name="moengine-telegram-sweep", daemon=True, target=self._sweep_loop
        )
        self._sweep_thread.start()

    def stop(self, timeout: float = 2.0) -> None:
        self._stop.set()
        if self._sweep_thread is not None:
            self._sweep_thread.join(timeout=timeout)
            self._sweep_thread = None
        with self._lock:
            runtimes = list(self._bots.values())
            self._bots.clear()
        for runtime in runtimes:
            self._stop_poll_thread(runtime, timeout=timeout)

    def get_me(self, token: str) -> dict[str, Any]:
        result = self._api(token, "/getMe")
        if not result.get("ok"):
            raise RuntimeError(result.get("description") or "Telegram getMe failed")
        info = result.get("result") or {}
        return {
            "id": info.get("id"),
            "username": info.get("username", ""),
            "first_name": info.get("first_name", ""),
        }

    def issue_bind_code(
        self, token: str, user_id: int, device_name: str
    ) -> dict[str, Any]:
        info = self.get_me(token)
        username = str(info.get("username", ""))
        runtime = self._token_runtime(token, username=username)
        code = self._new_bind_code()
        with self._lock:
            for existing in list(runtime.pending_binds.values()):
                if existing["user_id"] == user_id:
                    runtime.pending_binds.pop(existing["code"], None)
            runtime.pending_binds[code] = {
                "user_id": user_id,
                "device_name": device_name,
                "expires_at": time.time() + BIND_CODE_TTL_SECONDS,
            }
        self._start_poll_thread(runtime)
        return {
            "code": code,
            "expires_in": BIND_CODE_TTL_SECONDS,
            "username": username,
            "bot_id": info.get("id"),
        }

    def send(self, token: str, chat_id: int, text: str) -> dict[str, Any]:
        result: dict[str, Any] = {}
        for offset in range(0, len(text), MAX_MESSAGE_LENGTH):
            response = self._api(
                token,
                "/sendMessage",
                method="post",
                json={
                    "chat_id": chat_id,
                    "text": text[offset:offset + MAX_MESSAGE_LENGTH],
                    "parse_mode": "Markdown",
                    "disable_web_page_preview": True,
                },
                timeout=20,
            )
            if not response.get("ok"):
                raise RuntimeError(response.get("description") or "Telegram sendMessage failed")
            result = response
        return result

    def remove_bot_for_user(self, user_id: int, token: str) -> None:
        with self._lock:
            runtime = self._bots.get(token)
            if runtime is None:
                return
            runtime.bound_users.discard(user_id)
            runtime.chat_ids.pop(user_id, None)
            should_poll = runtime.should_poll()
        if not should_poll:
            self._stop_poll_thread(runtime)
            with self._lock:
                if not runtime.should_poll():
                    self._bots.pop(token, None)

    def sync_bot(self, token: str) -> None:
        with self._lock:
            runtime = self._bots.get(token)
            if runtime is None:
                return
            should_poll = runtime.should_poll()
        if should_poll:
            self._start_poll_thread(runtime)
        else:
            self._stop_poll_thread(runtime)

    def _token_runtime(self, token: str, *, username: str) -> TokenRuntime:
        with self._lock:
            runtime = self._bots.get(token)
            if runtime is None:
                runtime = TokenRuntime(token, username)
                self._bots[token] = runtime
            elif username and not runtime.username:
                runtime.username = username
            return runtime

    def _start_poll_thread(self, runtime: TokenRuntime) -> None:
        with self._lock:
            if runtime.thread is not None and runtime.thread.is_alive():
                return
            stop = threading.Event()
            runtime.stop_event = stop
            thread = threading.Thread(
                name=f"moengine-telegram-{runtime.token[:12]}",
                daemon=True,
                target=self._poll_loop,
                args=(runtime, stop),
            )
            runtime.thread = thread
        thread.start()

    def _stop_poll_thread(self, runtime: TokenRuntime, timeout: float = 2.0) -> None:
        with self._lock:
            stop = runtime.stop_event
            thread = runtime.thread
            runtime.stop_event = None
            runtime.thread = None
        if stop is not None:
            stop.set()
        if thread is not None:
            thread.join(timeout=timeout)

    def _poll_loop(self, runtime: TokenRuntime, stop: threading.Event) -> None:
        offset = 0
        delay = 1.0
        while not stop.is_set() and not self._stop.is_set():
            try:
                result = self._api(
                    runtime.token,
                    "/getUpdates",
                    params={"timeout": POLL_UPDATE_TIMEOUT, "offset": offset},
                    timeout=POLL_UPDATE_TIMEOUT + 15,
                )
                delay = 1.0
                if not result.get("ok"):
                    raise RuntimeError(result.get("description") or "Telegram getUpdates failed")
                for update in result.get("result", []):
                    update_id = int(update.get("update_id", 0))
                    if update_id >= offset:
                        offset = update_id + 1
                    self._process_update(runtime, update)
            except Exception:
                if not stop.is_set() and not self._stop.is_set():
                    logging.exception("Telegram poll failed for token %s", runtime.token[:12])
                stop.wait(delay)
                delay = min(delay * 2, 30.0)

    def _process_update(self, runtime: TokenRuntime, update: Mapping[str, Any]) -> None:
        message = update.get("message")
        if not isinstance(message, Mapping):
            return
        chat = message.get("chat")
        if not isinstance(chat, Mapping):
            return
        chat_id = chat.get("id")
        if not isinstance(chat_id, int):
            return
        text = message.get("text")
        if not isinstance(text, str):
            return
        text = text.strip()
        message_id = message.get("message_id")
        external_id = (
            str(message_id)
            if message_id is not None
            else f"tg-{chat_id}-{int(time.time() * 1000)}"
        )
        pending = self._pop_pending_code(runtime, text)
        if pending is not None:
            self._bind(runtime, pending, chat_id)
            return
        user_id = runtime.user_id_for_chat(chat_id)
        if user_id is None:
            self.send(
                runtime.token, chat_id, "绑定码无效或已过期,请在 MoEngine 控制台重新生成。"
            )
            return
        endpoint_id = self._endpoint_id_for_user(runtime.token, user_id)
        if endpoint_id is None:
            return
        try:
            result = self.notifications.dispatch_inbound(
                endpoint_id=endpoint_id,
                channel="telegram",
                external_message_id=external_id,
                text=text,
                sender_id=str(chat_id),
                raw=dict(message),
            )
        except Exception:
            # 一条消息处理失败不影响同一批的其他消息。
            logging.exception("Telegram inbound dispatch failed for token %s", runtime.token[:12])
            result = INBOUND_FAILED_REPLY
        if isinstance(result, str) and result:
            self.send(runtime.token, chat_id, result)

    def _pop_pending_code(
        self, runtime: TokenRuntime, text: str
    ) -> dict[str, Any] | None:
        with self._lock:
            pending = runtime.pending_binds.get(text)
            if pending is None:
                return None
            runtime.pending_binds.pop(text, None)
            if pending["expires_at"] <= time.time():
                return None
            return pending

    def _bind(
        self, runtime: TokenRuntime, pending: Mapping[str, Any], chat_id: int
    ) -> None:
        user_id = int(pending["user_id"])
        device_name = str(pending.get("device_name", ""))
        endpoint_id, created = self._ensure_endpoint(
            user_id,
            runtime.token,
            username=runtime.username,
            chat_id=chat_id,
            device_name=device_name,
        )
        with self._lock:
            runtime.bound_users.add(user_id)
            runtime.chat_ids[user_id] = chat_id
        if created:
            self.notifications._ensure_declared_routes_for_endpoint(endpoint_id)
        try:
            self.send(runtime.token, chat_id, "绑定成功,可以开始使用 Telegram 收发消息了。")
        except Exception:
            logging.exception(
                "Telegram bind confirmation failed for token %s", runtime.token[:12]
            )

    def _ensure_endpoint(
        self, user_id: int, token: str, *, username: str, chat_id: int, device_name: str
    ) -> tuple[str, bool]:
        now = int(time.time())
        endpoint_json = json.dumps(
            {
                "bot_token": token,
                "bot_username": username,
                "chat_id": chat_id,
            },
            separators=(",", ":"),
        )
        with self.database.transaction() as connection:
            row = connection.execute(
                """
                SELECT id FROM notification_endpoints
                WHERE user_id = ? AND channel = 'telegram' AND channel_instance_id = ?
                """,
                (user_id, token),
            ).fetchone()
            if row is not None:
                connection.execute(
                    """
                    UPDATE notification_endpoints SET endpoint_json = ?, device_name = ?,
                        enabled = 1, updated_at = ? WHERE id = ?
                    """,
                    (endpoint_json, device_name, now, row["id"]),
                )
                return str(row["id"]), False
            endpoint_id = f"me_{secrets.token_urlsafe(18)}"
            connection.execute(
                """
                INSERT INTO notification_endpoints(
                    id, user_id, app_id, channel, channel_instance_id, device_name,
                    capabilities_json, endpoint_json, enabled, keep_alive, created_at, updated_at
                ) VALUES (?, ?, 'moengine-console', 'telegram', ?, ?, '["outbound","inbound"]', ?, 1, 0, ?, ?)
                """,
                (endpoint_id, user_id, token, device_name, endpoint_json, now, now),
            )
            return endpoint_id, True

    def _endpoint_id_for_user(self, token: str, user_id: int) -> str | None:
        with self.database.reading() as connection:
            row = connection.execute(
                """
                SELECT id FROM notification_endpoints
                WHERE user_id = ? AND channel = 'telegram' AND channel_instance_id = ?
                  AND enabled = 1
                """,
                (user_id, token),
            ).fetchone()
        return str(row["id"]) if row is not None else None

    def _sweep_loop(self) -> None:
        while not self._stop.is_set():
            if self._stop.wait(POLL_SWEEP_SECONDS):
                return
            now = time.time()
            with self._lock:
                for runtime in list(self._bots.values()):
                    for code, pending in list(runtime.pending_binds.items()):
                        if pending["expires_at"] <= now:
                            runtime.pending_binds.pop(code, None)
            for token, runtime in list(self._bots.items()):
                if not runtime.should_poll() and runtime.is_polling():
                    self._stop_poll_thread(runtime)
                    with self._lock:
                        if not runtime.should_poll():
                            self._bots.pop(token, None)

    @staticmethod
    def _new_bind_code() -> str:
        return f"{secrets.randbelow(10 ** BIND_CODE_DIGITS):0{BIND_CODE_DIGITS}d}"

    def _api(
        self,
        token: str,
        path: str,
        *,
        params: Mapping[str, Any] | None = None,
        json: Any = None,
        timeout: int = 20,
        method: str = "get",
    ) -> dict[str, Any]:
        if not token:
            raise RuntimeError("Telegram bot token is missing")
        response = requests.request(
            method,
            f"{self.api_base}/bot{token}{path}",
            params=params,
            json=json,
            timeout=timeout,
        )
        response.raise_for_status()
        return response.json()
