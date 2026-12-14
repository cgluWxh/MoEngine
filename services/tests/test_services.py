"""moe-services 的单元测试：不联网、不启动渠道轮询，core 用假的 Apps 代替。

    cd services && ../.venv/bin/python -m unittest
"""
from __future__ import annotations

import json
import sqlite3
import tempfile
import time
import unittest
from pathlib import Path

from moe_services.core import InboundDeclaration
from moe_services.db import Database
from moe_services.migrate import migrate
from moe_services.notifications import ChannelRegistry, NotificationError, NotificationService


class FakeApps:
    def __init__(self) -> None:
        self.calls: list[dict] = []
        self.fail = False

    def ids(self) -> list[str]:
        return ["notes", "chat"]

    def display_name(self, app_id: str) -> str:
        return {"notes": "笔记", "chat": "聊天"}.get(app_id, app_id)

    def inbound_declarations(self) -> list[InboundDeclaration]:
        return [
            InboundDeclaration("notes", "nk ", "/api/inbound", False),
            InboundDeclaration("chat", None, "/inbound", True),
        ]

    def inbound_paths(self, app_id: str) -> set[str]:
        return {d.path for d in self.inbound_declarations() if d.app_id == app_id}

    def invoke_inbound(self, *, app_id, path, user_id, message):
        if self.fail:
            raise RuntimeError("app is down")
        self.calls.append({"app_id": app_id, "path": path, "user_id": user_id, "text": message["text"]})
        return f"{app_id}:{message['text']}"


class ServicesTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.db = Database(Path(self.tmp.name) / "services.sqlite")
        self.db.initialize()
        self.apps = FakeApps()
        self.service = NotificationService(self.db, ChannelRegistry({}), self.apps)

    def tearDown(self) -> None:
        self.tmp.cleanup()

    def wechat(self, user_id: int = 7) -> str:
        endpoint = self.service.register_endpoint(
            user_id=user_id, app_id="moengine-console", channel="wechat",
            device_name="微信", endpoint={"openid": f"o-{user_id}"},
        )
        return endpoint["id"]

    def test_declared_routes_and_dispatch(self) -> None:
        endpoint_id = self.wechat()
        routes = self.service.list_routes(user_id=7, endpoint_id=endpoint_id)
        self.assertEqual(
            sorted((r["prefix"] or "", r["target_app_id"], r["handler_name"], r["is_fallback"]) for r in routes),
            [("", "chat", "/inbound", 1), ("nk ", "notes", "/api/inbound", 0)],
        )
        # 前缀匹配并去掉前缀；没匹配的走 fallback。
        self.assertEqual(self.service.dispatch_inbound(
            endpoint_id=endpoint_id, channel="wechat", external_message_id="1", text="nk buy milk"), "notes:buy milk")
        self.assertEqual(self.service.dispatch_inbound(
            endpoint_id=endpoint_id, channel="wechat", external_message_id="2", text="hello"), "chat:hello")
        # 同一条消息只处理一次。
        self.assertIsNone(self.service.dispatch_inbound(
            endpoint_id=endpoint_id, channel="wechat", external_message_id="2", text="hello"))
        self.assertEqual([c["user_id"] for c in self.apps.calls], [7, 7])
        # 重复声明不会重复建路由。
        self.service.ensure_declared_inbound_routes()
        self.assertEqual(len(self.service.list_routes(user_id=7, endpoint_id=endpoint_id)), 2)

    def test_failed_inbound_is_recorded(self) -> None:
        endpoint_id = self.wechat()
        self.apps.fail = True
        with self.assertRaises(RuntimeError):
            self.service.dispatch_inbound(endpoint_id=endpoint_id, channel="wechat", external_message_id="x", text="hi")
        with self.db.reading() as connection:
            row = connection.execute("SELECT status, error FROM inbound_receipts").fetchone()
        self.assertEqual((row["status"], row["error"]), ("failed", "app is down"))

    def test_routes_must_target_declared_paths(self) -> None:
        endpoint_id = self.wechat()
        with self.assertRaises(NotificationError):
            self.service.create_route(
                user_id=7, endpoint_id=endpoint_id, prefix="x ", target_app_id="notes",
                handler_name="/not-declared", strip_prefix=True, is_fallback=False,
            )

    def test_send_prefixes_app_name_and_quick_endpoint(self) -> None:
        item = self.service.send(user_id=7, app_id="notes", title="提醒", body="喝水")
        self.assertEqual(item["title"], "笔记: 提醒")
        quick = self.service.get_quick_endpoint(user_id=7)
        self.assertTrue(quick["token"].startswith("mqp_"))
        self.service.send_quick(token=quick["token"], app_id="default", title="Ping", body="pong")
        titles = [n["title"] for n in self.service.list_notifications(user_id=7, limit=10)]
        self.assertCountEqual(titles, ["笔记: 提醒", "Ping"])


class MigrateTest(unittest.TestCase):
    def test_migrate_maps_handlers_and_skips_stale_deliveries(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            engine = Path(tmp) / "engine.db"
            schema = (Path(__file__).resolve().parents[1] / "moe_services" / "schema.sql").read_text()
            connection = sqlite3.connect(engine)
            connection.executescript(schema)
            now = int(time.time())
            connection.execute(
                "INSERT INTO notification_endpoints(id, user_id, channel, capabilities_json, endpoint_json, created_at)"
                " VALUES ('e1', 5, 'wechat', '[\"inbound\"]', ?, ?)",
                (json.dumps({"openid": "o"}), now),
            )
            for rid, app, handler in [("r1", "notekit", "rpost"), ("r2", "localtest", "message")]:
                connection.execute(
                    "INSERT INTO inbound_routes(id, endpoint_id, prefix, target_app_id, handler_name, created_at, updated_at)"
                    " VALUES (?, 'e1', ?, ?, ?, ?, ?)",
                    (rid, rid + " ", app, handler, now, now),
                )
            connection.execute(
                "INSERT INTO notifications(id, user_id, app_id, title, body, created_at) VALUES ('n1', 5, 'default', 't', 'b', ?)",
                (now,),
            )
            connection.execute(
                "INSERT INTO notification_deliveries(id, notification_id, endpoint_id, status, created_at, updated_at)"
                " VALUES ('d1', 'n1', 'e1', 'pending', ?, ?)",
                (now, now),
            )
            connection.commit()
            connection.close()

            target = Path(tmp) / "services.sqlite"
            counts = migrate(str(engine), str(target))
            self.assertEqual(counts["inbound_routes"], 1)
            self.assertEqual(counts["inbound_routes_dropped"], 1)
            self.assertEqual(counts["deliveries_skipped"], 1)
            out = sqlite3.connect(target)
            self.assertEqual(out.execute("SELECT handler_name FROM inbound_routes").fetchall(), [("/api/inbound/rpost",)])
            self.assertEqual(out.execute("SELECT status FROM notification_deliveries").fetchall(), [("skipped",)])
            out.close()
            with self.assertRaises(SystemExit):
                migrate(str(engine), str(target))


if __name__ == "__main__":
    unittest.main()
