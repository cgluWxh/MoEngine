from __future__ import annotations

import time
import unittest
from unittest.mock import patch

from server.apps import build_registry
from server.jobs import JobStore
from server.notifications import (
    ChannelRegistry,
    DeliveryResult,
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
        self.registry = build_registry()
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
        self.assertEqual(notification["deliveries"][0]["status"], "pending")

        claimed = self.notifications.claim_delivery()
        self.assertIsNotNone(claimed)
        assert claimed is not None
        self.notifications.deliver_claimed(claimed)

        latest = self.notifications.list_notifications(user_id=1)
        self.assertEqual(latest[0]["deliveries"][0]["status"], "delivered")
        self.assertEqual(latest[0]["deliveries"][0]["endpoint_id"], endpoint["id"])
        self.assertEqual(len(self.fake.delivered), 1)

    def test_existing_users_receive_quick_endpoints(self) -> None:
        self.assertEqual(self.notifications.ensure_quick_endpoints(), 1)
        endpoint = self.notifications.get_quick_endpoint(user_id=1)
        self.assertTrue(endpoint["token"].startswith("mqp_"))
        self.assertEqual(self.notifications.ensure_quick_endpoints(), 0)

    def test_once_job_can_send_a_notification_and_disables_after_run(self) -> None:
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
        saved = jobs.get(app_id="notekit", owner_user_id=1, job_id=claimed["id"])
        self.assertFalse(saved["enabled"])
        self.assertEqual(
            self.notifications.list_notifications(user_id=1)[0]["title"], "Scheduled"
        )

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
                {"id": "n1", "title": "Title", "body": "Body", "data": {}},
            )
        arguments = webpush.call_args.kwargs
        self.assertEqual(
            arguments["subscription_info"]["endpoint"],
            "https://proxy.example/any/fcm.googleapis.com/fcm/send/abc",
        )
        self.assertEqual(arguments["vapid_claims"]["aud"], "https://fcm.googleapis.com")
        self.assertEqual(subscription["endpoint"], "https://fcm.googleapis.com/fcm/send/abc")


if __name__ == "__main__":
    unittest.main()
