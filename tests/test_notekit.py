from __future__ import annotations

import json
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
        expected_time = datetime.fromtimestamp(
            projected["next_run_at"], ZoneInfo("Asia/Shanghai")
        ).strftime("%Y-%m-%d %H:%M")
        self.assertEqual(
            notification["title"], f"Notekit: Reminder 1-note-fire ({expected_time})"
        )
        self.assertEqual(notification["data"]["time_str"], expected_time)
        self.assertFalse(notification["data"]["ignoreClick"])
        self.assertEqual(notification["app_id"], "notekit")
        self.assertNotIn("url", notification["data"])
        self.assertEqual(jobs.list(app_id="notekit", owner_user_id=1), [])

    def test_reminder_truncates_notification_title_and_body(self) -> None:
        node = {
            "ky": "long-reminder",
            "leaves": [{"text": "b" * 10_050}],
            "reminder": {"plans": [{
                "dueDate": "2099-08-21", "repeatPlan": "once",
                "timeSensitive": True, "time": "09:00", "timeDelta": "0",
                "title": "t" * 400,
            }]},
        }
        response = self.client.post(
            "/api/v1/apps/notekit/sync",
            headers=self.headers,
            json={"cursor": 0, "items": [{
                "namespace": "db-main", "collection": "node",
                "key": "long-reminder", "value": node,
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
        self.assertEqual(len(notification["title"]), 300)
        self.assertTrue(notification["title"].endswith("…"))
        self.assertEqual(len(notification["body"]), 10_000)
        self.assertTrue(notification["body"].endswith("…"))
        self.assertEqual(jobs.list(app_id="notekit", owner_user_id=1), [])

    def test_delay_replaces_due_date_even_when_it_is_earlier(self) -> None:
        plan = ReminderPlan.from_node({
            "reminder": {"plans": [{
                "dueDate": "2026-08-22", "delay": "2026-08-20",
                "repeatPlan": "once", "timeSensitive": True,
                "time": "09:00", "timeDelta": "0",
            }]},
        })
        assert plan is not None
        self.assertEqual(plan.start_date.isoformat(), "2026-08-20")

    def test_pomo_job_uses_legacy_notification_text_and_is_deleted(self) -> None:
        run_at = int(time.time()) + 60
        response = self.client.post(
            "/api/v1/apps/notekit/jobs",
            headers=self.headers,
            json={
                "handler_name": "pomo.fire",
                "schedule_type": "once",
                "schedule": {"run_at": run_at},
                "payload": {"pomo_id": "focus-note", "duration": 25},
            },
        )
        self.assertEqual(response.status_code, 201)
        jobs = self.app.extensions["job_store"]
        claimed = jobs.claim_due(now=run_at)
        assert claimed is not None
        services = {
            "notifications": self.app.extensions["notification_service"],
            "config": self.app.extensions["engine_config"],
        }
        with patch("server.apps.notekit.pomo_jobs.time.time", return_value=run_at):
            result = jobs.execute(claimed, services)
        jobs.finish(claimed, result=result)

        notification = self.app.extensions["notification_service"].list_notifications(user_id=1)[0]
        expected_time = datetime.fromtimestamp(run_at, ZoneInfo("Asia/Shanghai")).strftime(
            "%Y-%m-%d %H:%M"
        )
        self.assertEqual(
            notification["title"],
            f"Notekit: Reminder 1-focus-note-0 ({expected_time})",
        )
        self.assertEqual(notification["body"], "Your 25 minutes pomo is over.")
        self.assertEqual(jobs.list(app_id="notekit", owner_user_id=1), [])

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

    def test_rpost_action_creates_a_fast_note_in_the_sync_store(self) -> None:
        response = self.client.post(
            "/api/v1/apps/notekit/actions/rpost",
            headers=self.headers,
            json={"content": "一条快速笔记"},
        )
        self.assertEqual(response.status_code, 200)
        result = response.get_json()
        self.assertEqual(result["type"], "notes")
        self.assertEqual(result["namespace"], "db-1-v2main")
        self.assertEqual(len(result["kys"]), 1)

        with self.app.extensions["database"].reading() as connection:
            rows = connection.execute(
                """
                SELECT record_key, value_json, server_seq FROM records
                WHERE app_id='notekit' AND space_id='user:1'
                  AND namespace='db-1-v2main' AND collection='node'
                ORDER BY server_seq
                """
            ).fetchall()
        self.assertEqual(len(rows), 3)
        self.assertGreater(rows[-1]["server_seq"], 0)
        node = json.loads(rows[-1]["value_json"])
        self.assertEqual(node["ori"], "一条快速笔记")
        self.assertTrue(node["pky"].endswith("-FastNote"))

    def test_rpost_action_creates_a_reminder_job(self) -> None:
        response = self.client.post(
            "/api/v1/apps/notekit/actions/rpost",
            headers=self.headers,
            json={
                "content": "交报告",
                "dateInfo": "2099-08-22 09:30",
                "notify": "true",
            },
        )
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.get_json()["type"], "reminders")
        jobs = self.app.extensions["job_store"].list(app_id="notekit", owner_user_id=1)
        self.assertEqual(len(jobs), 1)
        self.assertEqual(jobs[0]["handler_name"], "reminder.fire")

    def test_nk_inbound_route_creates_an_ai_reminder(self) -> None:
        database = self.app.extensions["database"]
        now = int(time.time())
        with database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO notification_endpoints(
                    id, user_id, app_id, channel, channel_instance_id, device_name,
                    capabilities_json, endpoint_json, enabled, created_at, updated_at
                ) VALUES ('inbound-1', 1, 'moengine-console', 'test', 'default', 'Test',
                          '["outbound","inbound"]', '{}', 1, ?, ?)
                """,
                (now, now),
            )
        notifications = self.app.extensions["notification_service"]
        notifications.ensure_declared_inbound_routes()
        with patch(
            "server.apps.notekit.rpost.generate_note_objects",
            return_value={
                "type": "reminders",
                "items": [{
                    "ori": "AI 创建的任务",
                    "dueDate": "2099-08-23",
                    "repeatPlan": "once",
                    "dayOfWeek": ["0"],
                    "dayOfMonth": 1,
                    "stepUnit": "day",
                    "step": 1,
                    "timeSensitive": True,
                    "time": "10:00",
                    "timeDelta": "0",
                }],
                "token_used": 12,
            },
        ) as generate:
            reply = notifications.dispatch_inbound(
                endpoint_id="inbound-1",
                channel="test",
                external_message_id="message-1",
                text="nk 明天提醒我处理文件",
            )
        self.assertIn("提醒创建成功", reply)
        generate.assert_called_once()
        self.assertEqual(generate.call_args.args[0], "明天提醒我处理文件")
        jobs = self.app.extensions["job_store"].list(app_id="notekit", owner_user_id=1)
        self.assertEqual(len(jobs), 1)
        with database.reading() as connection:
            route = connection.execute(
                "SELECT prefix, target_app_id, handler_name FROM inbound_routes WHERE endpoint_id='inbound-1'"
            ).fetchone()
        self.assertEqual(tuple(route), ("nk ", "notekit", "rpost"))


if __name__ == "__main__":
    unittest.main()
