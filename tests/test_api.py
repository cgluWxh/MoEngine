from __future__ import annotations

import tempfile
import time
import unittest
from io import BytesIO
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

import re

from server.app import create_app
from server.auth import import_user, legacy_password_hash
from server.config import EngineConfig


class ApiTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        config = EngineConfig.for_data_dir(Path(self.temporary_directory.name))
        self.app = create_app(config)
        self.app.testing = True
        database = self.app.extensions["database"]
        with database.transaction() as connection:
            import_user(
                connection,
                user_id=1,
                username="alice",
                password_hash=legacy_password_hash("secret"),
                created_at=int(time.time()),
            )
        self.client = self.app.test_client()

    def tearDown(self) -> None:
        self.temporary_directory.cleanup()

    def login(self) -> str:
        response = self.client.post(
            "/api/v1/auth/login",
            json={
                "app_id": "notekit",
                "username": "alice",
                "password": "secret",
                "device_name": "tests",
            },
        )
        self.assertEqual(response.status_code, 200)
        return response.get_json()["access_token"]

    def test_health_login_me_and_sync(self) -> None:
        self.assertEqual(self.client.get("/health").get_json(), {"status": "ok"})
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}

        me = self.client.get("/api/v1/auth/me", headers=headers)
        self.assertEqual(me.get_json()["user"], {"id": 1, "username": "alice"})

        response = self.client.post(
            "/api/v1/apps/notekit/sync",
            headers=headers,
            json={
                "cursor": 0,
                "items": [
                    {
                        "namespace": "db-main",
                        "collection": "node",
                        "key": "a",
                        "value": {"ky": "a", "updated": 1},
                    }
                ],
            },
        )
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertEqual(payload["changes"][0]["key"], "a")
        self.assertEqual(payload["saved"][0]["key"], "a")
        self.assertGreater(payload["next_cursor"], 0)

        needs_sync = self.client.post(
            "/api/v1/apps/notekit/sync/status",
            headers=headers,
            json={"cursor": 0},
        )
        self.assertEqual(needs_sync.status_code, 200)
        self.assertTrue(needs_sync.get_json()["need_sync"])

        up_to_date = self.client.post(
            "/api/v1/apps/notekit/sync/status",
            headers=headers,
            json={"cursor": payload["next_cursor"]},
        )
        self.assertEqual(up_to_date.status_code, 200)
        self.assertFalse(up_to_date.get_json()["need_sync"])

        logout = self.client.post("/api/v1/auth/logout", headers=headers)
        self.assertEqual(logout.status_code, 204)
        self.assertEqual(self.client.get("/api/v1/auth/me", headers=headers).status_code, 401)

    def test_root_redirects_to_console(self) -> None:
        response = self.client.get("/")
        self.assertEqual(response.status_code, 302)
        self.assertEqual(response.headers["Location"], "/console/")
        self.assertIn("MoEngine", self.client.get("/console/").get_data(as_text=True))

    def test_quick_notification_endpoint_supports_default_app_and_rotation(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        endpoint_response = self.client.get(
            "/api/v1/notification-quick-endpoint", headers=headers
        )
        self.assertEqual(endpoint_response.status_code, 200)
        path = endpoint_response.get_json()["endpoint"]["path"]

        sent = self.client.post(path, json={"title": "Quick", "msg": "Hello"})
        self.assertEqual(sent.status_code, 200)
        self.assertEqual(sent.get_json()["notification"]["app_id"], "default")
        self.assertEqual(sent.get_json()["notification"]["title"], "Quick")

        custom = self.client.get(
            path,
            query_string={"title": "Custom", "body": "Body", "app_id": "shortcut"},
        )
        self.assertEqual(custom.get_json()["notification"]["app_id"], "shortcut")
        self.assertEqual(custom.get_json()["notification"]["title"], "shortcut: Custom")

        rotated = self.client.post(
            "/api/v1/notification-quick-endpoint", headers=headers
        )
        self.assertNotEqual(rotated.get_json()["endpoint"]["path"], path)
        self.assertEqual(self.client.post(path, json={"msg": "old"}).status_code, 404)

    def test_owned_spaces_list_and_delete_manage_share_lifecycle(self) -> None:
        share_store = self.app.extensions["share_store"]
        share_store.replace(
            app_id="notekit",
            owner_user_id=1,
            share_id="1-root",
            root_key="root",
            records=({"ky": "root", "ori": "Shared note"},),
            file_ids=(),
            metadata={"title": "Shared note"},
        )
        headers = {"Authorization": f"Bearer {self.login()}"}

        response = self.client.get(
            "/api/v1/apps/notekit/spaces",
            headers=headers,
            query_string={"access_mode": "public_read", "kind": "share"},
        )
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertFalse(payload["has_more"])
        self.assertEqual(len(payload["spaces"]), 1)
        space = payload["spaces"][0]
        self.assertEqual(space["id"], "share:1-root")
        self.assertEqual(space["public_key"], "1-root")
        self.assertEqual(space["metadata"]["title"], "Shared note")
        self.assertEqual(space["metadata"]["_moengine_kind"], "share")
        self.assertEqual(space["record_count"], 1)

        matched = self.client.get(
            "/api/v1/apps/notekit/spaces",
            headers=headers,
            query_string={"kind": "share", "query": "Shared"},
        )
        self.assertEqual(len(matched.get_json()["spaces"]), 1)
        unmatched = self.client.get(
            "/api/v1/apps/notekit/spaces",
            headers=headers,
            query_string={"kind": "share", "query": "Missing title"},
        )
        self.assertEqual(unmatched.get_json()["spaces"], [])

        deleted = self.client.delete(
            "/api/v1/apps/notekit/spaces/share:1-root", headers=headers
        )
        self.assertEqual(deleted.status_code, 204)
        missing = self.client.get("/api/v1/apps/notekit/shares/1-root")
        self.assertEqual(missing.status_code, 404)
        database = self.app.extensions["database"]
        with database.reading() as connection:
            self.assertEqual(
                connection.execute(
                    "SELECT COUNT(*) AS count FROM access_grants WHERE app_id='notekit'"
                ).fetchone()["count"],
                0,
            )

    def test_direct_login_returns_complete_bootstrap(self) -> None:
        response = self.client.post(
            "/api/v1/auth/login",
            json={
                "app_id": "notekit",
                "username": "alice",
                "password": "secret",
                "device_name": "vite",
            },
        )
        self.assertEqual(response.status_code, 200)
        payload = response.get_json()
        self.assertTrue(payload["access_token"].startswith("ne_"))
        self.assertGreater(payload["expires_at"], int(time.time()))
        self.assertEqual(payload["bootstrap"]["user"], {"id": 1, "username": "alice"})
        self.assertEqual(payload["bootstrap"]["engine"]["api_base_url"], "http://localhost")
        self.assertEqual(payload["bootstrap"]["app"]["id"], "notekit")
        self.assertEqual(payload["bootstrap"]["app"]["display_name"], "Notekit")
        self.assertEqual(
            payload["bootstrap"]["app"]["client_config"]["notification_base_url"],
            "https://n.831.moe/v2/",
        )
        self.assertNotIn("vapid_public_key", payload["bootstrap"]["app"]["client_config"])

    def test_sso_login_callback_exchange_and_session_reuse(self) -> None:
        callback_url = "http://localhost:3000/v2/bootstrap.html"
        response = self.client.get(
            "/auth/sso",
            query_string={
                "app_id": "notekit",
                "callback_url": callback_url,
                "state": "first-state",
            },
        )
        self.assertEqual(response.status_code, 200)
        self.assertIn("登录到 MoEngine SSO", response.get_data(as_text=True))
        self.assertIn("返回 Notekit", response.get_data(as_text=True))
        match = re.search(r'name="csrf_token" value="([^"]+)"', response.get_data(as_text=True))
        self.assertIsNotNone(match)
        assert match is not None

        response = self.client.post(
            "/auth/sso",
            data={
                "app_id": "notekit",
                "callback_url": callback_url,
                "state": "first-state",
                "csrf_token": match.group(1),
                "username": "alice",
                "password": "secret",
            },
        )
        self.assertEqual(response.status_code, 303)
        callback = urlsplit(response.headers["Location"])
        query = parse_qs(callback.query)
        self.assertEqual(f"{callback.scheme}://{callback.netloc}{callback.path}", callback_url)
        self.assertEqual(query["state"], ["first-state"])
        self.assertNotIn("access_token", query)
        code = query["code"][0]

        exchange = self.client.post(
            "/api/v1/auth/exchange",
            json={
                "app_id": "notekit",
                "callback_url": callback_url,
                "code": code,
                "device_name": "notekit-vite",
            },
        )
        self.assertEqual(exchange.status_code, 200)
        payload = exchange.get_json()
        self.assertEqual(payload["bootstrap"]["user"]["username"], "alice")
        self.assertNotIn("vapid_public_key", payload["bootstrap"]["app"]["client_config"])

        reused = self.client.post(
            "/api/v1/auth/exchange",
            json={"app_id": "notekit", "callback_url": callback_url, "code": code},
        )
        self.assertEqual(reused.status_code, 400)
        self.assertEqual(reused.get_json()["error"], "invalid_code")

        second = self.client.get(
            "/auth/sso",
            query_string={
                "app_id": "notekit",
                "callback_url": callback_url,
                "state": "second-state",
            },
        )
        self.assertEqual(second.status_code, 303)
        self.assertEqual(parse_qs(urlsplit(second.headers["Location"]).query)["state"], ["second-state"])

    def test_sso_rejects_unregistered_callback(self) -> None:
        response = self.client.get(
            "/auth/sso",
            query_string={
                "app_id": "notekit",
                "callback_url": "https://attacker.example/callback",
                "state": "state",
            },
        )
        self.assertEqual(response.status_code, 400)
        self.assertNotIn("Location", response.headers)

    def test_sync_requires_auth_for_default_private_space(self) -> None:
        response = self.client.post(
            "/api/v1/apps/notekit/sync",
            json={"cursor": 0, "items": []},
        )
        self.assertEqual(response.status_code, 403)

    def test_registered_origin_receives_cors_headers(self) -> None:
        response = self.client.options(
            "/api/v1/apps/notekit/sync",
            headers={"Origin": "http://localhost:5173"},
        )
        self.assertEqual(response.status_code, 204)
        self.assertEqual(
            response.headers["Access-Control-Allow-Origin"],
            "http://localhost:5173",
        )


    def test_file_upload_list_download_range_and_soft_delete(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        content = b"hello moengine file"
        response = self.client.post(
            "/api/v1/apps/notekit/files",
            headers=headers,
            data={
                "file": (BytesIO(content), "hello.txt"),
                "metadata": '{"source":"api-test"}',
            },
            content_type="multipart/form-data",
        )
        self.assertEqual(response.status_code, 201)
        item = response.get_json()["file"]
        self.assertEqual(item["original_name"], "hello.txt")
        self.assertEqual(item["extension"], "txt")
        self.assertEqual(item["size_bytes"], len(content))
        self.assertEqual(item["metadata"]["source"], "api-test")

        listed = self.client.get("/api/v1/apps/notekit/files", headers=headers)
        self.assertEqual([value["id"] for value in listed.get_json()["files"]], [item["id"]])
        content_url = f"/api/v1/apps/notekit/files/{item['id']}/content"
        downloaded = self.client.get(content_url, headers=headers, buffered=True)
        self.assertEqual(downloaded.data, content)
        downloaded.close()
        ranged = self.client.get(
            content_url, headers={**headers, "Range": "bytes=0-4"}, buffered=True
        )
        self.assertEqual(ranged.status_code, 206)
        self.assertEqual(ranged.data, b"hello")
        ranged.close()

        deleted = self.client.delete(
            f"/api/v1/apps/notekit/files/{item['id']}", headers=headers
        )
        self.assertEqual(deleted.status_code, 204)
        self.assertEqual(
            self.client.get(
                f"/api/v1/apps/notekit/files/{item['id']}", headers=headers
            ).status_code,
            404,
        )
        with self.app.extensions["database"].reading() as connection:
            row = connection.execute(
                "SELECT status, deleted_at FROM files WHERE id = ?", (item["id"],)
            ).fetchone()
        self.assertEqual(row["status"], -2)
        self.assertIsNotNone(row["deleted_at"])

    def test_share_replaces_text_and_grants_public_file_access(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        uploaded = self.client.post(
            "/api/v1/apps/notekit/files",
            headers=headers,
            data={"file": (BytesIO(b"shared bytes"), "shared.txt")},
            content_type="multipart/form-data",
        ).get_json()["file"]
        with self.app.extensions["database"].transaction() as connection:
            connection.execute(
                "UPDATE files SET legacy_path = ? WHERE id = ?",
                ("data/shared.txt", uploaded["id"]),
            )
        share_url = "/api/v1/apps/notekit/shares/1-root-node"
        first = self.client.put(
            share_url,
            headers=headers,
            json={
                "root_key": "root-node",
                "records": [
                    {"ky": "root-node", "content": "first"},
                    {"ky": "child", "content": "child"},
                ],
                "file_ids": [uploaded["id"]],
                "metadata": {"title": "Shared note"},
            },
        )
        self.assertEqual(first.status_code, 200)

        public = self.client.get(share_url)
        self.assertEqual(public.status_code, 200)
        self.assertEqual(len(public.get_json()["share"]["records"]), 2)
        action_public = self.client.post(
            "/api/v1/apps/notekit/actions/share/get",
            json={"share_id": "1-root-node"},
        )
        self.assertEqual(action_public.status_code, 200)
        self.assertEqual(action_public.get_json()["share"]["space_id"], "share:1-root-node")
        shared_file = self.client.get(
            f"/api/v1/apps/notekit/files/{uploaded['id']}/content",
            query_string={"access_key": "1-root-node"},
            headers={"Range": "bytes=0-5"},
        )
        self.assertEqual(shared_file.status_code, 206)
        self.assertEqual(shared_file.data, b"shared")
        shared_file.close()

        legacy_share_url = "/api/v1/apps/notekit/shares/1-legacy"
        legacy = self.client.put(
            legacy_share_url,
            headers=headers,
            json={
                "root_key": "legacy",
                "records": [{"ky": "legacy", "leaves": [{"path": "data/shared.txt"}]}],
            },
        )
        self.assertEqual(legacy.status_code, 200)
        legacy_file = self.client.get(
            f"{legacy_share_url}/files/content",
            query_string={"legacy_path": "data/shared.txt"},
        )
        self.assertEqual(legacy_file.data, b"shared bytes")
        legacy_file.close()

        replaced = self.client.post(
            "/api/v1/apps/notekit/actions/share/replace",
            headers=headers,
            json={
                "share_id": "1-root-node",
                "root_key": "root-node",
                "records": [{"ky": "root-node", "content": "second"}],
                "file_ids": [],
            },
        )
        self.assertEqual(replaced.status_code, 200)
        latest = self.client.get(share_url).get_json()["share"]
        self.assertEqual(latest["records"], [{"content": "second", "ky": "root-node"}])
        self.assertEqual(
            self.client.get(f"{share_url}/files/{uploaded['id']}/content").status_code,
            404,
        )
        with self.app.extensions["database"].reading() as connection:
            tables = {row["name"] for row in connection.execute(
                "SELECT name FROM sqlite_master WHERE type='table'"
            )}
            self.assertNotIn("shares", tables)
            self.assertNotIn("share_records", tables)
            self.assertNotIn("share_files", tables)
            self.assertEqual(connection.execute(
                "SELECT count(*) FROM records WHERE app_id='notekit' AND space_id='share:1-root-node'"
            ).fetchone()[0], 1)

    def test_share_id_is_bound_to_authenticated_owner_and_root(self) -> None:
        token = self.login()
        response = self.client.put(
            "/api/v1/apps/notekit/shares/2-root",
            headers={"Authorization": f"Bearer {token}"},
            json={"root_key": "root", "records": [{"ky": "root"}]},
        )
        self.assertEqual(response.status_code, 400)


if __name__ == "__main__":
    unittest.main()
