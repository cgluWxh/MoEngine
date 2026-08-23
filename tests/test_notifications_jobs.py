from __future__ import annotations

import json
import time
import unittest
from unittest.mock import patch

import requests

from server.app_registry import build_registry
from server.ilink import ILinkRuntime
from server.jobs import JobNotFound, JobStore
from server.notifications import (
    ChannelRegistry,
    DeliveryResult,
    ILinkChannel,
    NotificationError,
    NotificationService,
    PermanentDeliveryError,
    TelegramChannel,
    WebPushChannel,
)
from server.telegram import TelegramRuntime
from tests.helpers import TemporaryDatabase


class FakeChannel:
    name = "test"
    capabilities = ("outbound", "inbound")

    def __init__(self) -> None:
        self.delivered: list[tuple[object, object]] = []

    def deliver(self, endpoint, notification):
        self.delivered.append((endpoint, notification))
        return DeliveryResult(provider_message_id="provider-1", response={"accepted": True})


class NotificationAndJobTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = TemporaryDatabase()
        self.temporary.add_user()
        self.registry = build_registry("app.localhost")
        self.channels = ChannelRegistry({})
        self.fake = FakeChannel()
        self.channels.register(self.fake)
        self.notifications = NotificationService(
            self.temporary.database, self.channels, self.registry
        )

    def tearDown(self) -> None:
        self.temporary.close()

    def test_notification_delivery_is_persisted_and_visible(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="notekit",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        notification = self.notifications.send(
            user_id=1,
            app_id="notekit",
            title="Title",
            body="Body",
            data={"url": "https://example.test/note"},
        )
        self.assertEqual(notification["data"]["url"], "https://example.test/note")
        self.assertEqual(notification["title"], "Notekit: Title")
        self.assertEqual(notification["deliveries"][0]["status"], "pending")

        claimed = self.notifications.claim_delivery()
        self.assertIsNotNone(claimed)
        assert claimed is not None
        self.notifications.deliver_claimed(claimed)

        latest = self.notifications.list_notifications(user_id=1)
        self.assertEqual(latest[0]["deliveries"][0]["status"], "delivered")
        self.assertEqual(latest[0]["deliveries"][0]["endpoint_id"], endpoint["id"])
        self.assertEqual(len(self.fake.delivered), 1)

    def test_expired_notification_history_is_purged(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1, app_id="notekit", channel="test",
            device_name="Test device", endpoint={"address": "one"},
        )
        expired = self.notifications.send(
            user_id=1, app_id="notekit", title="Expired", body="Body"
        )
        retained = self.notifications.send(
            user_id=1, app_id="notekit", title="Retained", body="Body"
        )
        now = int(time.time())
        with self.temporary.database.transaction() as connection:
            connection.execute(
                "UPDATE notifications SET created_at=? WHERE id=?",
                (now - 14 * 86400 - 1, expired["id"]),
            )
            connection.execute(
                "UPDATE notifications SET created_at=? WHERE id=?",
                (now - 14 * 86400, retained["id"]),
            )
            connection.execute(
                "INSERT INTO inbound_receipts(id, channel, endpoint_id, external_message_id, received_at, route_id, status) VALUES (?, ?, ?, ?, ?, NULL, ?)",
                ("old-receipt", "test", endpoint["id"], "old", now - 3 * 86400 - 1, "handled"),
            )
            connection.execute(
                "INSERT INTO inbound_receipts(id, channel, endpoint_id, external_message_id, received_at, route_id, status) VALUES (?, ?, ?, ?, ?, NULL, ?)",
                ("current-receipt", "test", endpoint["id"], "current", now - 3 * 86400, "handled"),
            )

        self.assertEqual(self.notifications.purge_expired_inbound_receipts(now=now), 1)
        self.assertEqual(self.notifications.purge_expired_notifications(now=now), 1)
        with self.temporary.database.reading() as connection:
            receipt_ids = [row["id"] for row in connection.execute(
                "SELECT id FROM inbound_receipts ORDER BY id"
            )]
            notification_ids = [row["id"] for row in connection.execute(
                "SELECT id FROM notifications ORDER BY id"
            )]
            delivery_ids = [row["notification_id"] for row in connection.execute(
                "SELECT notification_id FROM notification_deliveries ORDER BY notification_id"
            )]
        self.assertEqual(receipt_ids, ["current-receipt"])
        self.assertEqual(notification_ids, [retained["id"]])
        self.assertEqual(delivery_ids, [retained["id"]])

    def test_other_apps_keep_notification_urls(self) -> None:
        notification = self.notifications.send(
            user_id=1,
            app_id="moengine-console",
            title="Title",
            body="Body",
            data={"url": "https://example.test/app"},
        )
        self.assertEqual(notification["data"]["url"], "https://example.test/app")
        self.assertEqual(notification["title"], "MoEngine: Title")

    def test_notification_title_is_optional(self) -> None:
        notification = self.notifications.send(
            user_id=1, app_id="notekit", title="", body="Body only"
        )
        self.assertEqual(notification["title"], "")

    def test_default_and_unknown_quick_apps_format_titles(self) -> None:
        default = self.notifications.send(
            user_id=1, app_id="default", title="Title", body="Body"
        )
        unknown = self.notifications.send(
            user_id=1, app_id="My Shortcut", title="Title", body="Body"
        )
        self.assertEqual(default["title"], "Title")
        self.assertEqual(unknown["title"], "My Shortcut: Title")

    def test_delivery_preferences_route_each_app_to_specific_endpoints(self) -> None:
        first = self.notifications.register_endpoint(
            user_id=1, app_id="moengine-console", channel="test",
            device_name="First", endpoint={"address": "one"},
        )
        second = self.notifications.register_endpoint(
            user_id=1, app_id="moengine-console", channel="test",
            device_name="Second", endpoint={"address": "two"},
        )
        self.notifications.replace_delivery_preferences(
            user_id=1, app_id="default",
            endpoints={first["id"]: True, second["id"]: False},
        )
        inherited = self.notifications.send(
            user_id=1, app_id="external", title="Inherited", body="Body"
        )
        self.assertEqual(
            [item["endpoint_id"] for item in inherited["deliveries"]], [first["id"]]
        )

        self.notifications.replace_delivery_preferences(
            user_id=1, app_id="external",
            endpoints={first["id"]: False, second["id"]: True},
        )
        exact = self.notifications.send(
            user_id=1, app_id="external", title="Exact", body="Body"
        )
        self.assertEqual(
            [item["endpoint_id"] for item in exact["deliveries"]], [second["id"]]
        )

    def test_only_external_delivery_preferences_can_be_deleted(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1, app_id="moengine-console", channel="test",
            device_name="Device", endpoint={"address": "one"},
        )
        values = {endpoint["id"]: False}
        for app_id in ("default", "notekit", "external"):
            self.notifications.replace_delivery_preferences(
                user_id=1, app_id=app_id, endpoints=values
            )
        with self.assertRaises(NotificationError):
            self.notifications.delete_delivery_preferences(user_id=1, app_id="default")
        with self.assertRaises(NotificationError):
            self.notifications.delete_delivery_preferences(user_id=1, app_id="notekit")
        self.notifications.delete_delivery_preferences(user_id=1, app_id="external")
        sources = self.notifications.list_delivery_settings(user_id=1)["sources"]
        self.assertNotIn("external", {item["app_id"] for item in sources})

    def test_existing_users_receive_quick_endpoints(self) -> None:
        self.assertEqual(self.notifications.ensure_quick_endpoints(), 1)
        endpoint = self.notifications.get_quick_endpoint(user_id=1)
        self.assertTrue(endpoint["token"].startswith("mqp_"))
        self.assertEqual(self.notifications.ensure_quick_endpoints(), 0)

    def test_once_job_can_send_a_notification_and_is_deleted_after_run(self) -> None:
        jobs = JobStore(self.temporary.database, self.registry)
        now = int(time.time())
        jobs.create(
            app_id="notekit",
            owner_user_id=1,
            handler_name="notification.send",
            schedule_type="once",
            schedule={"run_at": now},
            payload={"title": "Scheduled", "body": "Hello"},
        )
        claimed = jobs.claim_due(now=now)
        self.assertIsNotNone(claimed)
        assert claimed is not None
        result = jobs.execute(claimed, {"notifications": self.notifications})
        jobs.finish(claimed, result=result)
        with self.assertRaises(JobNotFound):
            jobs.get(app_id="notekit", owner_user_id=1, job_id=claimed["id"])
        self.assertEqual(
            self.notifications.list_notifications(user_id=1)[0]["title"], "Notekit: Scheduled"
        )

    def test_repeating_job_is_retained_with_its_next_run(self) -> None:
        jobs = JobStore(self.temporary.database, self.registry)
        now = int(time.time())
        created = jobs.create(
            app_id="notekit",
            owner_user_id=1,
            handler_name="notification.send",
            schedule_type="interval",
            schedule={"seconds": 60, "start_at": now},
            payload={"title": "Scheduled", "body": "Hello"},
        )
        claimed = jobs.claim_due(now=created["next_run_at"])
        assert claimed is not None
        result = jobs.execute(claimed, {"notifications": self.notifications})
        with patch("server.jobs.time.time", return_value=created["next_run_at"]):
            jobs.finish(claimed, result=result)
        saved = jobs.get(app_id="notekit", owner_user_id=1, job_id=claimed["id"])
        self.assertTrue(saved["enabled"])
        self.assertEqual(saved["next_run_at"], created["next_run_at"] + 60)

    def test_fcm_webpush_uses_proxy_but_keeps_google_audience(self) -> None:
        channel = WebPushChannel(
            {
                "vapid_private": "private",
                "vapid_subject": "mailto:test@example.com",
                "webpush_fcm_proxy": "https://proxy.example/any/fcm.googleapis.com",
            }
        )
        subscription = {
            "endpoint": "https://fcm.googleapis.com/fcm/send/abc",
            "keys": {"p256dh": "key", "auth": "auth"},
        }
        with patch("pywebpush.webpush") as webpush:
            webpush.return_value.status_code = 201
            channel.deliver(
                subscription,
                {"id": "n1", "app_id": "notekit", "title": "Title", "body": "Body", "data": {}},
            )
        arguments = webpush.call_args.kwargs
        self.assertEqual(
            arguments["subscription_info"]["endpoint"],
            "https://proxy.example/any/fcm.googleapis.com/fcm/send/abc",
        )
        self.assertEqual(arguments["vapid_claims"]["aud"], "https://fcm.googleapis.com")
        self.assertIn('"appId": "notekit"', arguments["data"])
        self.assertEqual(subscription["endpoint"], "https://fcm.googleapis.com/fcm/send/abc")

    def test_webpush_uses_notification_as_the_untitled_default_source(self) -> None:
        channel = WebPushChannel({"vapid_private": "private"})
        subscription = {
            "endpoint": "https://push.example/subscription",
            "keys": {"p256dh": "key", "auth": "auth"},
        }
        with patch("pywebpush.webpush") as webpush:
            webpush.return_value.status_code = 201
            channel.deliver(
                subscription,
                {"id": "n1", "app_id": "default", "title": "", "body": "Body", "data": {}},
            )
        payload = json.loads(webpush.call_args.kwargs["data"])
        self.assertEqual(payload["title"], "Notification")

    def test_keep_alive_lifecycle_and_ilink_token_redaction(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="ilink",
            device_name="iLink bot",
            endpoint={
                "bot_user_id": "bot-1",
                "token": "secret",
                "base_url": "https://ilink.example",
                "account_id": "acct-1",
            },
            channel_instance_id="bot-1",
        )
        self.assertFalse(endpoint["keep_alive"])
        self.assertEqual(endpoint["endpoint"].get("token"), "••••••••")

        updated = self.notifications.update_endpoint(
            user_id=1, endpoint_id=endpoint["id"], device_name=None, enabled=None, keep_alive=True
        )
        self.assertTrue(updated["keep_alive"])

        self.notifications.delete_endpoint(user_id=1, endpoint_id=endpoint["id"])
        self.assertEqual(self.notifications.list_endpoints(user_id=1), [])

    def test_ilink_runtime_loads_bots_from_database(self) -> None:
        self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="ilink",
            device_name="iLink bot",
            endpoint={
                "bot_user_id": "bot-1",
                "token": "secret",
                "base_url": "https://ilink.example",
                "account_id": "acct-1",
            },
            channel_instance_id="bot-1",
        )
        runtime = ILinkRuntime(self.temporary.database, self.notifications, ILinkChannel())
        with patch("server.ilink.threading.Thread"):
            runtime.start()
        try:
            self.assertIn("bot-1", runtime._bots)
            self.assertEqual(runtime._bots["bot-1"].user_id, 1)
            self.assertTrue(runtime._bots["bot-1"].keep_alive is False)
        finally:
            runtime.remove_bot("bot-1")
            self.assertNotIn("bot-1", runtime._bots)

    def test_ilink_formats_only_present_titles_as_markdown(self) -> None:
        channel = ILinkChannel()
        sent: list[str] = []
        channel.bind_sender(lambda _user_id, text: sent.append(text) or {})
        endpoint = {"bot_user_id": "bot-1"}
        channel.deliver(
            endpoint,
            {"id": "n1", "app_id": "notes", "title": "Notes: Title", "body": "Body"},
        )
        channel.deliver(
            endpoint,
            {
                "id": "n2", "app_id": "notes", "app_name": "Notes",
                "title": "", "body": "Body only",
            },
        )
        self.assertEqual(sent, ["**Notes: Title**\n\nBody", "Notes: Body only"])

    def test_ilink_runtime_caches_outbound_without_context_when_keep_alive(self) -> None:
        runtime = ILinkRuntime(self.temporary.database, self.notifications, ILinkChannel())
        with patch("server.ilink.threading.Thread"):
            runtime.add_bot(
                "bot-2",
                token="secret",
                base_url="https://ilink.example",
                account_id="acct-2",
                user_id=1,
                device_name="iLink bot",
                keep_alive=True,
            )
        try:
            result = runtime.send("bot-2", "delayed message")
            self.assertEqual(result, {"cached": True})
            with runtime._lock:
                cache = runtime._msg_cache["bot-2"]
            self.assertEqual(cache, ["delayed message"])
        finally:
            runtime.remove_bot("bot-2")

    def test_telegram_channel_delivery_and_redaction(self) -> None:
        channel = TelegramChannel()
        sent: dict[str, object] = {}

        def sender(token, chat_id, text):
            sent["token"] = token
            sent["chat_id"] = chat_id
            sent["text"] = text
            return {"ok": True, "result": {"message_id": 9}}

        channel.bind_sender(sender)
        result = channel.deliver(
            {"bot_token": "tok", "chat_id": 111},
            {
                "id": "n1", "app_id": "notekit", "title": "T", "body": "B",
                "data": {"source": "notekit", "taskID": "x", "time_str": "now"},
            },
        )
        self.assertIsInstance(result, DeliveryResult)
        self.assertEqual(sent["chat_id"], 111)
        self.assertEqual(sent["text"], "*T*\n\nB")

        channel.deliver(
            {"bot_token": "tok", "chat_id": 111},
            {
                "id": "n2", "app_id": "notekit", "app_name": "Notekit",
                "title": "", "body": "Body only", "data": {},
            },
        )
        self.assertEqual(sent["text"], "Notekit: Body only")

        channel.deliver(
            {"bot_token": "tok", "chat_id": 111},
            {"id": "n3", "app_id": "default", "title": "", "body": "Default body", "data": {}},
        )
        self.assertEqual(sent["text"], "Default body")

        unbound = TelegramChannel()
        unbound.bind_sender(sender)
        with self.assertRaises(PermanentDeliveryError):
            unbound.deliver(
                {"bot_token": "tok"},
                {"id": "n1", "app_id": "default", "title": "T", "body": "B", "data": {}},
            )

    def test_telegram_channel_treats_blocked_user_as_permanent(self) -> None:
        class FakeResponse:
            def __init__(self, status_code, body):
                self.status_code = status_code
                self._body = body

            def json(self):
                return self._body

        channel = TelegramChannel()

        def blocked(token, chat_id, text):
            raise requests.HTTPError(
                response=FakeResponse(403, {"ok": False, "description": "bot was blocked by the user"})
            )

        channel.bind_sender(blocked)
        with self.assertRaises(PermanentDeliveryError):
            channel.deliver(
                {"bot_token": "tok", "chat_id": 111},
                {"id": "n1", "app_id": "default", "title": "T", "body": "B", "data": {}},
            )

    def test_telegram_bind_code_binds_user_and_creates_endpoint(self) -> None:
        runtime = TelegramRuntime(self.temporary.database, self.notifications, TelegramChannel())
        with patch("server.telegram.threading.Thread"), patch.object(runtime, "_api") as api:
            api.return_value = {"ok": True, "result": {"id": 100, "username": "testbot"}}
            result = runtime.issue_bind_code("token-1", user_id=1, device_name="My bot")
            code = result["code"]
            self.assertTrue(code.isdigit())
            self.assertEqual(len(code), 6)
            self.assertEqual(result["expires_in"], 15 * 60)
            runtime._process_update(
                runtime._bots["token-1"],
                {"update_id": 1, "message": {"message_id": 11, "chat": {"id": 222}, "text": code}},
            )
        endpoints = [
            item for item in self.notifications.list_endpoints(user_id=1)
            if item["channel"] == "telegram"
        ]
        self.assertEqual(len(endpoints), 1)
        self.assertEqual(endpoints[0]["endpoint"]["chat_id"], 222)
        self.assertEqual(endpoints[0]["channel_instance_id"], "token-1")
        self.assertEqual(endpoints[0]["endpoint"].get("bot_token"), "••••••••")
        with runtime._lock:
            token_runtime = runtime._bots["token-1"]
            self.assertIn(1, token_runtime.bound_users)
            self.assertEqual(token_runtime.chat_ids[1], 222)
            self.assertEqual(token_runtime.pending_binds, {})

    def test_telegram_expired_bind_code_does_not_bind(self) -> None:
        runtime = TelegramRuntime(self.temporary.database, self.notifications, TelegramChannel())
        with patch("server.telegram.threading.Thread"), patch.object(runtime, "_api") as api:
            api.return_value = {"ok": True, "result": {"id": 1, "username": "bot"}}
            result = runtime.issue_bind_code("tok", 1, "d")
            token_runtime = runtime._bots["tok"]
            with patch("server.telegram.time.time", return_value=time.time() + 15 * 60 + 1):
                runtime._process_update(
                    token_runtime,
                    {"update_id": 1, "message": {"message_id": 1, "chat": {"id": 222}, "text": result["code"]}},
                )
        endpoints = [
            item for item in self.notifications.list_endpoints(user_id=1)
            if item["channel"] == "telegram"
        ]
        self.assertEqual(endpoints, [])

    def test_telegram_two_users_share_one_bot_token(self) -> None:
        self.temporary.add_user(user_id=2, username="bob")
        runtime = TelegramRuntime(self.temporary.database, self.notifications, TelegramChannel())
        with patch("server.telegram.threading.Thread"), patch.object(runtime, "_api") as api:
            api.return_value = {"ok": True, "result": {"id": 100, "username": "shared"}}
            for user_id in (1, 2):
                result = runtime.issue_bind_code("shared", user_id, "d")
                runtime._process_update(
                    runtime._bots["shared"],
                    {
                        "update_id": user_id,
                        "message": {
                            "message_id": 10 + user_id,
                            "chat": {"id": 200 + user_id},
                            "text": result["code"],
                        },
                    },
                )
        endpoints = [
            *[item for item in self.notifications.list_endpoints(user_id=1) if item["channel"] == "telegram"],
            *[item for item in self.notifications.list_endpoints(user_id=2) if item["channel"] == "telegram"],
        ]
        self.assertEqual(len(endpoints), 2)
        with runtime._lock:
            self.assertEqual(list(runtime._bots.keys()), ["shared"])
            self.assertEqual(runtime._bots["shared"].chat_ids, {1: 201, 2: 202})

    def test_telegram_inbound_dispatches_for_bound_chat(self) -> None:
        runtime = TelegramRuntime(self.temporary.database, self.notifications, TelegramChannel())
        with patch("server.telegram.threading.Thread"), patch.object(runtime, "_api") as api:
            api.return_value = {"ok": True, "result": {"id": 1, "username": "bot"}}
            result = runtime.issue_bind_code("tok", 1, "d")
            runtime._process_update(
                runtime._bots["tok"],
                {"update_id": 1, "message": {"message_id": 10, "chat": {"id": 222}, "text": result["code"]}},
            )
            with patch.object(runtime, "send") as send, patch.object(
                self.notifications, "dispatch_inbound"
            ) as dispatch:
                dispatch.return_value = "normal reply"
                runtime._process_update(
                    runtime._bots["tok"],
                    {"update_id": 2, "message": {"message_id": 11, "chat": {"id": 222}, "text": "hello"}},
                )
                kwargs = dispatch.call_args.kwargs
                self.assertEqual(kwargs["channel"], "telegram")
                self.assertEqual(kwargs["external_message_id"], "11")
                self.assertEqual(kwargs["text"], "hello")
                self.assertEqual(kwargs["sender_id"], "222")
                send.assert_called_once_with("tok", 222, "normal reply")
                kwargs["extra_reply"]("hi back")
                send.assert_called_with("tok", 222, "hi back")
                self.assertEqual(send.call_count, 2)
        dispatch.assert_called_once()

    def test_telegram_remove_user_stops_idle_poll(self) -> None:
        runtime = TelegramRuntime(self.temporary.database, self.notifications, TelegramChannel())
        with patch("server.telegram.threading.Thread"), patch.object(runtime, "_api") as api:
            api.return_value = {"ok": True, "result": {"id": 1, "username": "bot"}}
            result = runtime.issue_bind_code("tok", 1, "d")
            runtime._process_update(
                runtime._bots["tok"],
                {"update_id": 1, "message": {"message_id": 1, "chat": {"id": 222}, "text": result["code"]}},
            )
        runtime.remove_bot_for_user(1, "tok")
        with runtime._lock:
            self.assertEqual(runtime._bots, {})

    def test_localtest_auto_declares_fallback_route(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        routes = self.notifications.list_routes(user_id=1, endpoint_id=endpoint["id"])
        fallbacks = [route for route in routes if route["is_fallback"]]
        self.assertTrue(
            any(
                route["target_app_id"] == "localtest" and route["handler_name"] == "all"
                for route in fallbacks
            )
        )

    def test_localtest_fallback_receives_unmatched_inbound(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        result = self.notifications.dispatch_inbound(
            endpoint_id=endpoint["id"], channel="test",
            external_message_id="m-1", text="random hello", sender_id="s-1",
        )
        self.assertEqual(result, "random hello")

    def test_telegram_rebind_does_not_redeclare_deleted_routes(self) -> None:
        runtime = TelegramRuntime(self.temporary.database, self.notifications, TelegramChannel())

        def bind_once(message_id: int, update_id: int) -> None:
            with patch("server.telegram.threading.Thread"), patch.object(runtime, "_api") as api:
                api.return_value = {"ok": True, "result": {"id": 1, "username": "bot"}}
                result = runtime.issue_bind_code("tok", 1, "d")
                runtime._process_update(
                    runtime._bots["tok"],
                    {
                        "update_id": update_id,
                        "message": {"message_id": message_id, "chat": {"id": 222}, "text": result["code"]},
                    },
                )

        bind_once(message_id=1, update_id=1)
        endpoints = [
            item for item in self.notifications.list_endpoints(user_id=1)
            if item["channel"] == "telegram"
        ]
        self.assertEqual(len(endpoints), 1)
        routes = self.notifications.list_routes(user_id=1, endpoint_id=endpoints[0]["id"])
        fallback = next(route for route in routes if route["is_fallback"])
        self.notifications.delete_route(user_id=1, route_id=fallback["id"])
        bind_once(message_id=2, update_id=2)
        after = self.notifications.list_routes(user_id=1, endpoint_id=endpoints[0]["id"])
        self.assertFalse(any(route["is_fallback"] for route in after))

    def test_re_registered_endpoint_keeps_custom_routes(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        routes = self.notifications.list_routes(user_id=1, endpoint_id=endpoint["id"])
        nk = next(route for route in routes if route["prefix"] == "nk ")
        self.notifications.delete_route(user_id=1, route_id=nk["id"])
        self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        after = self.notifications.list_routes(user_id=1, endpoint_id=endpoint["id"])
        self.assertFalse(any(route["prefix"] == "nk " for route in after))

    def test_create_route_rejects_duplicate_prefix_and_fallback(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        with self.assertRaises(NotificationError):
            self.notifications.create_route(
                user_id=1, endpoint_id=endpoint["id"], prefix="nk ",
                target_app_id="notekit", handler_name="rpost",
                strip_prefix=True, is_fallback=False,
            )
        with self.assertRaises(NotificationError):
            self.notifications.create_route(
                user_id=1, endpoint_id=endpoint["id"], prefix=None,
                target_app_id="localtest", handler_name="all",
                strip_prefix=True, is_fallback=True,
            )


    def test_stale_routes_do_not_crash_dispatch(self) -> None:
        endpoint = self.notifications.register_endpoint(
            user_id=1,
            app_id="moengine-console",
            channel="test",
            device_name="Test device",
            endpoint={"address": "one"},
        )
        now = int(time.time())
        with self.temporary.database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO inbound_routes(id, endpoint_id, prefix, target_app_id, handler_name,
                    strip_prefix, is_fallback, priority, enabled, created_at, updated_at)
                VALUES (?, ?, 'stale-app ', 'removed-app', 'ghost', 1, 0, 0, 1, ?, ?)
                """,
                (f"mr_stale_app_{now}", endpoint["id"], now, now),
            )
            connection.execute(
                """
                INSERT INTO inbound_routes(id, endpoint_id, prefix, target_app_id, handler_name,
                    strip_prefix, is_fallback, priority, enabled, created_at, updated_at)
                VALUES (?, ?, 'stale-handler ', 'localtest', 'ghost', 1, 0, 0, 1, ?, ?)
                """,
                (f"mr_stale_handler_{now}", endpoint["id"], now, now),
            )
        for text, message_id in (("stale-app hello", "m-app"), ("stale-handler hello", "m-handler")):
            result = self.notifications.dispatch_inbound(
                endpoint_id=endpoint["id"], channel="test",
                external_message_id=message_id, text=text, sender_id="s-1",
            )
            self.assertIsNone(result)
        with self.temporary.database.reading() as connection:
            rows = connection.execute(
                "SELECT status, error FROM inbound_receipts WHERE external_message_id IN ('m-app', 'm-handler') ORDER BY external_message_id"
            ).fetchall()
        self.assertEqual([row["status"] for row in rows], ["failed", "failed"])
        self.assertTrue(all("stale route" in (row["error"] or "") for row in rows))


if __name__ == "__main__":
    unittest.main()
