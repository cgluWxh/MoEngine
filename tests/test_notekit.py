from __future__ import annotations

import tempfile
import time
import unittest
from unittest.mock import patch
from datetime import datetime
from pathlib import Path
from zoneinfo import ZoneInfo

from server.app import create_app
from server.apps.notekit.parse_task import parse_task_input
from server.apps.notekit.reminder_models import ReminderPlan
from server.apps.notekit.reminder_schedule import next_trigger_at
from server.auth import import_user, legacy_password_hash
from server.config import EngineConfig


class NoteKitTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        self.app = create_app(
            EngineConfig(
                data_dir=Path(self.temporary.name),
                channel_config={"default_timezone": "Asia/Shanghai"},
            )
        )
        self.app.testing = True
        with self.app.extensions["database"].transaction() as connection:
            import_user(
                connection,
                user_id=1,
                username="alice",
                password_hash=legacy_password_hash("secret"),
                created_at=int(time.time()),
            )
        self.client = self.app.test_client()
        login = self.client.post(
            "/api/v1/auth/login",
            json={"app_id": "notekit", "username": "alice", "password": "secret"},
        )
        self.headers = {"Authorization": f"Bearer {login.get_json()['access_token']}"}

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def test_parse_task_action_preserves_notekit_shape(self) -> None:
        response = self.client.post(
            "/api/v1/apps/notekit/actions/parse-task",
            headers=self.headers,
            json={"content": "明天下午三点提前30分钟"},
        )
        self.assertEqual(response.status_code, 200)
        plan = response.get_json()["tasks"][0]
        self.assertEqual(plan["time"], "15:00")
        self.assertTrue(plan["timeSensitive"])
        self.assertEqual(plan["timeDelta"], "0,-30m")

    def test_sync_projects_and_removes_reminder_jobs(self) -> None:
        node = {
            "ky": "note-1",
            "leaves": [{"text": "Call Alice"}],
            "reminder": {"plans": [{
                "dueDate": "2099-08-21",
                "repeatPlan": "once",
                "timeSensitive": True,
                "time": "09:00",
                "timeDelta": "0,-30m",
            }]},
        }
        response = self.client.post(
            "/api/v1/apps/notekit/sync",
            headers=self.headers,
            json={"cursor": 0, "items": [{
                "namespace": "db-main", "collection": "node", "key": "note-1", "value": node,
            }]},
        )
        self.assertEqual(response.status_code, 200)
        jobs = self.app.extensions["job_store"].list(app_id="notekit", owner_user_id=1)
        self.assertEqual({job["source_slot"] for job in jobs}, {"delta:0", "delta:-1800"})

        node.pop("reminder")
        response = self.client.post(
            "/api/v1/apps/notekit/sync",
            headers=self.headers,
            json={"cursor": 0, "items": [{
                "namespace": "db-main", "collection": "node", "key": "note-1", "value": node,
            }]},
        )
        self.assertEqual(response.status_code, 200)
        self.assertEqual(
            self.app.extensions["job_store"].list(app_id="notekit", owner_user_id=1),
            [],
        )

    def test_projected_once_job_creates_moengine_notification(self) -> None:
        node = {
            "ky": "note-fire",
            "leaves": [{"text": "Projected notification"}],
            "reminder": {"plans": [{
                "dueDate": "2099-08-21", "repeatPlan": "once",
                "timeSensitive": True, "time": "09:00", "timeDelta": "0",
            }]},
        }
        response = self.client.post(
            "/api/v1/apps/notekit/sync",
            headers=self.headers,
            json={"cursor": 0, "items": [{
                "namespace": "db-main", "collection": "node", "key": "note-fire", "value": node,
            }]},
        )
        self.assertEqual(response.status_code, 200)
        jobs = self.app.extensions["job_store"]
        projected = jobs.list(app_id="notekit", owner_user_id=1)[0]
        claimed = jobs.claim_due(now=projected["next_run_at"])
        assert claimed is not None
        services = {
            "database": self.app.extensions["database"],
            "notifications": self.app.extensions["notification_service"],
            "config": self.app.extensions["engine_config"],
        }
        with patch("server.apps.notekit.reminder_jobs.time.time", return_value=projected["next_run_at"]):
            result = jobs.execute(claimed, services)
        jobs.finish(claimed, result=result)
        notification = self.app.extensions["notification_service"].list_notifications(user_id=1)[0]
        self.assertEqual(notification["body"], "Projected notification")
        self.assertEqual(notification["app_id"], "notekit")
        self.assertIn("/v2/note-fire?", notification["data"]["url"])
        self.assertFalse(jobs.get(app_id="notekit", owner_user_id=1, job_id=claimed["id"])["enabled"])

    def test_month_end_and_interval_months_use_calendar_dates(self) -> None:
        zone = ZoneInfo("America/Los_Angeles")
        monthly = ReminderPlan.from_node({
            "reminder": {"plans": [{
                "dueDate": "2026-01-31", "repeatPlan": "monthly",
                "dayOfMonth": "end", "timeSensitive": True,
                "time": "09:00", "timeDelta": "0",
            }]},
        })
        assert monthly is not None
        after = int(datetime(2026, 2, 1, tzinfo=zone).timestamp())
        trigger = next_trigger_at(monthly, offset_seconds=0, timezone=zone, after_timestamp=after)
        self.assertEqual(datetime.fromtimestamp(trigger, zone).date().isoformat(), "2026-02-28")

        interval = ReminderPlan.from_node({
            "reminder": {"plans": [{
                "dueDate": "2026-01-31", "repeatPlan": "interval",
                "step": 1, "stepUnit": "month", "timeSensitive": True,
                "time": "09:00", "timeDelta": "0",
            }]},
        })
        assert interval is not None
        trigger = next_trigger_at(interval, offset_seconds=0, timezone=zone, after_timestamp=after)
        self.assertEqual(datetime.fromtimestamp(trigger, zone).date().isoformat(), "2026-02-28")

    def test_regex_parser_can_be_injected_with_user_time(self) -> None:
        now = datetime(2026, 8, 21, 10, 0, tzinfo=ZoneInfo("Asia/Shanghai"))
        result = parse_task_input("明天上午九点", now=now)
        self.assertEqual(result["tasks"][0]["dueDate"], "2026-08-22")
        self.assertEqual(result["tasks"][0]["time"], "09:00")


if __name__ == "__main__":
    unittest.main()
