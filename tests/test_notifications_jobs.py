from __future__ import annotations

import time
import unittest
from unittest.mock import patch

from server.app_registry import build_registry
from server.ilink import ILinkRuntime
from server.jobs import JobNotFound, JobStore
from server.notifications import (
    ChannelRegistry,
    DeliveryResult,
    ILinkChannel,
    NotificationService,
    WebPushChannel,
)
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
        self.assertNotIn("url", notification["data"])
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

    def test_default_and_unknown_quick_apps_format_titles(self) -> None:
        default = self.notifications.send(
            user_id=1, app_id="default", title="Title", body="Body"
        )
        unknown = self.notifications.send(
            user_id=1, app_id="My Shortcut", title="Title", body="Body"
        )
        self.assertEqual(default["title"], "Title")
        self.assertEqual(unknown["title"], "My Shortcut: Title")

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


if __name__ == "__main__":
    unittest.main()
