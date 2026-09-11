from __future__ import annotations

import tempfile
import time
import unittest
from datetime import timedelta
from io import BytesIO
from pathlib import Path
from urllib.parse import parse_qs, urlsplit
from unittest import mock

import re

from server.app import create_app
from server.auth import import_user, legacy_password_hash
from server.config import EngineConfig
from tests.helpers import HostBoundClient


class ApiTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        config = EngineConfig(
            data_dir=Path(self.temporary_directory.name),
            channel_config={"wechat_token": "test"},
        )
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
        self.client = HostBoundClient(self.app.test_client())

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
        self.assertEqual(
            me.get_json()["user"],
            {"id": 1, "username": "alice", "is_admin": False},
        )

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

    def test_admin_api_rejects_anonymous_and_non_admin(self) -> None:
        self.assertEqual(self.client.get("/api/v1/admin/apps").status_code, 401)
        self.assertEqual(
            self.client.post("/api/v1/admin/apps/notekit/reload/git").status_code,
            401,
        )
        token = self.login()
        response = self.client.get(
            "/api/v1/admin/apps",
            headers={"Authorization": f"Bearer {token}"},
        )
        self.assertEqual(response.status_code, 403)
        self.assertEqual(
            self.client.post(
                "/api/v1/admin/apps/notekit/reload/local",
                headers={"Authorization": f"Bearer {token}"},
            ).status_code,
            403,
        )

    def test_anonymous_paste_space_write_and_point_read(self) -> None:
        created = self.client.post("/api/v1/apps/notekit/pastes")
        self.assertEqual(created.status_code, 200)
        space = created.get_json()
        self.assertTrue(space["id"].startswith("paste:"))
        self.assertIsNone(space["owner_user_id"])
        self.assertEqual(space["access_mode"], "public_rw")
        self.assertFalse(space["enumerable"])

        written = self.client.post(
            "/api/v1/apps/notekit/sync",
            json={
                "cursor": 0,
                "space_id": space["id"],
                "read": False,
                "items": [{"namespace": "kv", "collection": "main", "key": "content", "value": "hello"}],
            },
        )
        self.assertEqual(written.status_code, 200)
        self.assertEqual(len(written.get_json()["saved"]), 1)
        self.assertEqual(written.get_json()["changes"], [])

        read = self.client.get(
            f"/api/v1/apps/notekit/records/{space['id']}/kv/main/content"
        )
        self.assertEqual(read.status_code, 200)
        self.assertEqual(read.get_json()["record"], {"value": "hello"})

        missing = self.client.get(
            f"/api/v1/apps/notekit/records/{space['id']}/kv/main/nope"
        )
        self.assertEqual(missing.status_code, 404)

        info = self.client.get(f"/api/v1/apps/notekit/spaces/{space['id']}")
        self.assertEqual(info.status_code, 200)
        self.assertFalse(info.get_json()["enumerable"])

        denied = self.client.post(
            "/api/v1/apps/notekit/sync",
            json={"cursor": 0, "space_id": space["id"]},
        )
        self.assertEqual(denied.status_code, 403)

    def sso_establish_session(self):
        params = {
            "app_id": "notekit",
            "callback_url": "http://localhost:3000/v2/bootstrap.html",
            "state": "test-state",
        }
        page = self.client.get("/auth/sso", query_string=params)
        self.assertEqual(page.status_code, 200)
        csrf = re.search(
            r'name="csrf_token" value="([^"]+)"', page.get_data(as_text=True)
        ).group(1)
        response = self.client.post(
            "/auth/sso",
            data={**params, "csrf_token": csrf, "username": "alice", "password": "secret"},
        )
        self.assertEqual(response.status_code, 303)
        self.assertIn("code=nec_", response.headers["Location"])
        return response

    def test_sso_session_is_persistent_for_31_days(self) -> None:
        response = self.sso_establish_session()
        set_cookie = response.headers.get("Set-Cookie", "")
        self.assertIn("moengine_sso=", set_cookie)
        self.assertIn("Expires=", set_cookie)
        self.assertEqual(self.app.config["PERMANENT_SESSION_LIFETIME"], timedelta(days=31))

    def test_password_change_invalidates_existing_sso_session(self) -> None:
        self.sso_establish_session()
        self.assertFalse(self.sso_shows_login_form())
        auth = self.app.extensions["auth_service"]
        code, _ = auth.create_account_auth_code()
        auth.consume_account_auth_code(code, "alice", "new-secret")
        self.assertTrue(self.sso_shows_login_form())

    def sso_shows_login_form(self) -> bool:
        params = {
            "app_id": "notekit",
            "callback_url": "http://localhost:3000/v2/bootstrap.html",
            "state": "test-state",
        }
        page = self.client.get("/auth/sso", query_string=params)
        return page.status_code == 200 and "csrf_token" in page.get_data(as_text=True)

    def test_sso_logout_clears_session(self) -> None:
        self.sso_establish_session()
        self.assertFalse(self.sso_shows_login_form())

        logout = self.client.post(
            "/api/v1/auth/logout", headers={"Authorization": f"Bearer {self.login()}"}
        )
        self.assertEqual(logout.status_code, 204)
        self.assertTrue(self.sso_shows_login_form())

    def test_sso_logout_endpoint_redirects_to_allowed_next(self) -> None:
        self.sso_establish_session()

        response = self.client.get(
            "/auth/sso/logout",
            query_string={"next": "http://localhost:3000/v2/bootstrap.html"},
        )
        self.assertEqual(response.status_code, 302)
        self.assertEqual(
            response.headers["Location"], "http://localhost:3000/v2/bootstrap.html"
        )
        self.assertTrue(self.sso_shows_login_form())

    def test_sso_logout_endpoint_rejects_foreign_next(self) -> None:
        self.sso_establish_session()

        response = self.client.get(
            "/auth/sso/logout", query_string={"next": "https://evil.example.com/x"}
        )
        self.assertEqual(response.status_code, 302)
        self.assertEqual(response.headers["Location"], "/console/")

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

        untitled = self.client.post(path, json={"msg": "No title"})
        self.assertEqual(untitled.status_code, 200)
        self.assertEqual(untitled.get_json()["notification"]["app_id"], "default")
        self.assertEqual(untitled.get_json()["notification"]["title"], "")

        untitled_get = self.client.get(path, query_string={"body": "No title either"})
        self.assertEqual(untitled_get.status_code, 200)
        self.assertEqual(untitled_get.get_json()["notification"]["title"], "")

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

    def test_notification_delivery_settings_replace_and_delete_external_sources(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        endpoint = self.client.post(
            "/api/v1/apps/moengine-console/notification-endpoints",
            headers=headers,
            json={
                "channel": "wecom", "device_name": "Work",
                "endpoint": {"user_id": "alice"},
            },
        ).get_json()["endpoint"]
        settings_url = "/api/v1/notification-delivery-settings"

        saved = self.client.put(
            settings_url, headers=headers,
            json={"app_id": "external-build", "endpoints": {endpoint["id"]: False}},
        )
        self.assertEqual(saved.status_code, 200)
        self.assertTrue(saved.get_json()["source"]["deletable"])
        listed = self.client.get(settings_url, headers=headers).get_json()
        external = next(
            source for source in listed["sources"] if source["app_id"] == "external-build"
        )
        self.assertFalse(external["endpoints"][endpoint["id"]])

        installed = self.client.put(
            settings_url, headers=headers,
            json={"app_id": "notekit", "endpoints": {endpoint["id"]: True}},
        )
        self.assertEqual(installed.status_code, 200)
        denied = self.client.delete(
            settings_url, headers=headers, json={"app_id": "notekit"}
        )
        self.assertEqual(denied.status_code, 400)

        deleted = self.client.delete(
            settings_url, headers=headers, json={"app_id": "external-build"}
        )
        self.assertEqual(deleted.status_code, 204)
        sources = self.client.get(settings_url, headers=headers).get_json()["sources"]
        self.assertNotIn("external-build", {source["app_id"] for source in sources})
        self.assertEqual(self.client.get(settings_url).status_code, 401)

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
        self.assertEqual(
            payload["bootstrap"]["user"],
            {"id": 1, "username": "alice", "is_admin": False},
        )
        self.assertEqual(payload["bootstrap"]["engine"]["api_base_url"], "http://app.localhost:4532")
        self.assertEqual(
            payload["bootstrap"]["engine"]["sso_login_url"],
            "http://app.localhost:4532/auth/sso",
        )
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

    def test_user_settings_timezone_roundtrip(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}

        initial = self.client.get("/api/v1/user/settings", headers=headers)
        self.assertEqual(initial.status_code, 200)
        self.assertEqual(initial.get_json()["settings"]["timezone"], "UTC")

        updated = self.client.put(
            "/api/v1/user/settings", headers=headers, json={"timezone": "Asia/Shanghai"}
        )
        self.assertEqual(updated.status_code, 200)
        self.assertEqual(updated.get_json()["settings"]["timezone"], "Asia/Shanghai")

        fetched = self.client.get("/api/v1/user/settings", headers=headers)
        self.assertEqual(fetched.get_json()["settings"]["timezone"], "Asia/Shanghai")

        bad = self.client.put(
            "/api/v1/user/settings", headers=headers, json={"timezone": "Mars/Olympus"}
        )
        self.assertEqual(bad.status_code, 400)
        self.assertEqual(bad.get_json()["error"], "invalid_request")

        unauth = self.client.get("/api/v1/user/settings")
        self.assertEqual(unauth.status_code, 401)

    def test_channel_wizard_registers_wecom_and_wechat_endpoints(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        app_url = "/api/v1/apps/moengine-console"

        wecom = self.client.post(
            f"{app_url}/notification-endpoints",
            headers=headers,
            json={
                "channel": "wecom",
                "device_name": "Work account",
                "endpoint": {"user_id": "JerryZhang"},
            },
        )
        self.assertEqual(wecom.status_code, 201)
        wecom_endpoint = wecom.get_json()["endpoint"]
        self.assertEqual(wecom_endpoint["channel"], "wecom")
        self.assertEqual(wecom_endpoint["endpoint"]["user_id"], "JerryZhang")
        self.assertFalse(wecom_endpoint["keep_alive"])

        wechat = self.client.post(
            f"{app_url}/notification-endpoints",
            headers=headers,
            json={
                "channel": "wechat",
                "device_name": "Official account",
                "endpoint": {"openid": "oSMZR7test"},
            },
        )
        self.assertEqual(wechat.status_code, 201)
        self.assertEqual(wechat.get_json()["endpoint"]["channel"], "wechat")

    def test_keep_alive_toggle_and_ilink_token_redaction(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        app_url = "/api/v1/apps/moengine-console"

        endpoint = self.client.post(
            f"{app_url}/notification-endpoints",
            headers=headers,
            json={
                "channel": "ilink",
                "channel_instance_id": "bot-1",
                "device_name": "iLink bot",
                "endpoint": {
                    "bot_user_id": "bot-1",
                    "token": "secret-token",
                    "base_url": "https://ilink.example",
                    "account_id": "acct-1",
                },
            },
        ).get_json()["endpoint"]
        self.assertEqual(endpoint["endpoint"].get("token"), "••••••••")

        toggled = self.client.patch(
            f"{app_url}/notification-endpoints/{endpoint['id']}",
            headers=headers,
            json={"keep_alive": True},
        )
        self.assertEqual(toggled.status_code, 200)
        self.assertTrue(toggled.get_json()["endpoint"]["keep_alive"])

    def test_ilink_qr_and_bind_endpoints(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        app_url = "/api/v1/apps/moengine-console"

        with unittest.mock.patch(
            "server.app.fetch_ilink_qr",
            return_value={"qrcode": "qr-1", "qrcode_img_content": "https://wx.example/qr"},
        ):
            qr = self.client.get(f"{app_url}/ilink/qr", headers=headers)
        self.assertEqual(qr.status_code, 200)
        self.assertEqual(qr.get_json()["qrcode"], "qr-1")

        with unittest.mock.patch(
            "server.app.poll_ilink_qr",
            return_value={
                "status": "confirmed",
                "bot_token": "tok",
                "ilink_bot_id": "acct-1",
                "ilink_user_id": "user-1",
                "base_url": "https://ilink.example",
            },
        ):
            status = self.client.get(
                f"{app_url}/ilink/qr/qr-1/status", headers=headers
            )
        self.assertEqual(status.status_code, 200)
        self.assertEqual(status.get_json()["status"], "confirmed")

        runtime = self.app.extensions["engine_runtime"]
        with unittest.mock.patch.object(runtime.ilink, "add_bot") as add_bot:
            add_bot.return_value = ("me_ilink", True)
            bind = self.client.post(
                f"{app_url}/ilink/bind",
                headers=headers,
                json={
                    "bot_token": "tok",
                    "ilink_bot_id": "acct-1",
                    "ilink_user_id": "user-1",
                    "base_url": "https://ilink.example",
                },
            )
        self.assertEqual(bind.status_code, 201)
        add_bot.assert_called_once()
        _, kwargs = add_bot.call_args
        self.assertEqual(kwargs["token"], "tok")
        self.assertEqual(kwargs["user_id"], 1)

        unauth = self.client.get(f"{app_url}/ilink/qr")
        self.assertEqual(unauth.status_code, 401)

    def test_wechat_inbound_routes_by_database_openid(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        app_url = "/api/v1/apps/moengine-console"
        self.client.post(
            f"{app_url}/notification-endpoints",
            headers=headers,
            json={
                "channel": "wechat",
                "device_name": "Official account",
                "endpoint": {"openid": "oSMZR7known"},
            },
        )

        config = self.app.extensions["engine_config"]
        wechat_token = str(config.channel_config.get("wechat_token", "")) or "test"
        base = {
            "signature": "",
            "timestamp": "1700000000",
            "nonce": "nonce",
        }

        def signed(**extra):
            signature_token = wechat_token or "test"
            joined = "".join(sorted((signature_token, base["timestamp"], base["nonce"])))
            import hashlib

            payload = {**base, **extra, "signature": hashlib.sha1(joined.encode()).hexdigest()}
            return payload

        xml = (
            "<xml>"
            f"<ToUserName><![CDATA[gh_bot]]></ToUserName>"
            f"<FromUserName><![CDATA[oSMZR7known]]></FromUserName>"
            "<MsgType><![CDATA[text]]></MsgType>"
            "<Content><![CDATA[nk 明天提醒我]]></Content>"
            "<MsgId><![CDATA[msg-1]]></MsgId>"
            "</xml>"
        )
        response = self.client.post(
            "/inbound/wechat", data=xml, content_type="application/xml", query_string=signed()
        )
        self.assertEqual(response.status_code, 200)

        unknown_xml = xml.replace("oSMZR7known", "oSMZR7unknown")
        unknown = self.client.post(
            "/inbound/wechat",
            data=unknown_xml,
            content_type="application/xml",
            query_string=signed(),
        )
        self.assertEqual(unknown.status_code, 200)
        self.assertIn("未登记的微信账号 oSMZR7unknown", unknown.get_data(as_text=True))

    def test_telegram_botinfo_and_bind_endpoints(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        app_url = "/api/v1/apps/moengine-console"
        runtime = self.app.extensions["engine_runtime"]

        with mock.patch.object(runtime.telegram, "get_me") as get_me:
            get_me.return_value = {"id": 100, "username": "testbot", "first_name": "Bot"}
            info = self.client.get(f"{app_url}/telegram/botinfo?token=tok", headers=headers)
        self.assertEqual(info.status_code, 200)
        self.assertEqual(info.get_json()["username"], "testbot")

        with mock.patch.object(runtime.telegram, "issue_bind_code") as issue:
            issue.return_value = {
                "code": "123456", "expires_in": 900, "username": "testbot", "bot_id": 100,
            }
            bind = self.client.post(
                f"{app_url}/telegram/bind",
                headers=headers,
                json={"bot_token": "tok", "device_name": "My bot"},
            )
        self.assertEqual(bind.status_code, 201)
        self.assertEqual(bind.get_json()["code"], "123456")
        issue.assert_called_once()
        self.assertEqual(issue.call_args.args, ("tok", 1, "My bot"))

        bad = self.client.post(
            f"{app_url}/telegram/bind", headers=headers, json={"bot_token": ""}
        )
        self.assertEqual(bad.status_code, 400)

        unauth = self.client.get(f"{app_url}/telegram/botinfo?token=tok")
        self.assertEqual(unauth.status_code, 401)

    def test_telegram_endpoint_delete_unbinds_and_patch_syncs_runtime(self) -> None:
        token = self.login()
        headers = {"Authorization": f"Bearer {token}"}
        app_url = "/api/v1/apps/moengine-console"
        runtime = self.app.extensions["engine_runtime"]
        database = self.app.extensions["database"]
        now = int(time.time())
        with database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO notification_endpoints(
                    id, user_id, app_id, channel, channel_instance_id, device_name,
                    capabilities_json, endpoint_json, enabled, keep_alive, created_at, updated_at
                ) VALUES ('me_tg', 1, 'moengine-console', 'telegram', 'tok', 'My bot',
                    '["outbound","inbound"]', '{"bot_token":"tok","chat_id":222}', 1, 0, ?, ?)
                """,
                (now, now),
            )

        with mock.patch.object(runtime.telegram, "sync_bot") as sync_bot:
            patched = self.client.patch(
                f"{app_url}/notification-endpoints/me_tg", headers=headers, json={"enabled": False}
            )
        self.assertEqual(patched.status_code, 200)
        self.assertFalse(patched.get_json()["endpoint"]["enabled"])
        sync_bot.assert_called_once_with("tok")

        with mock.patch.object(runtime.telegram, "remove_bot_for_user") as remove:
            response = self.client.delete(
                f"{app_url}/notification-endpoints/me_tg", headers=headers
            )
        self.assertEqual(response.status_code, 204)
        remove.assert_called_once_with(1, "tok")


class AdminApiTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        config = EngineConfig(
            data_dir=Path(self.temporary_directory.name),
            admin_user_ids=frozenset({1, 9}),
        )
        self.app = create_app(config)
        self.app.testing = True
        with self.app.extensions["database"].transaction() as connection:
            import_user(
                connection,
                user_id=1,
                username="alice",
                password_hash=legacy_password_hash("secret"),
                created_at=int(time.time()),
            )
        self.client = HostBoundClient(self.app.test_client())
        login = self.client.post(
            "/api/v1/auth/login",
            json={
                "app_id": "gptweb",
                "username": "alice",
                "password": "secret",
            },
        )
        self.token = login.get_json()["access_token"]
        self.headers = {"Authorization": f"Bearer {self.token}"}

    def tearDown(self) -> None:
        self.temporary_directory.cleanup()

    def test_admin_identity_and_app_management(self) -> None:
        me = self.client.get("/api/v1/auth/me", headers=self.headers)
        self.assertEqual(
            me.get_json()["user"],
            {"id": 1, "username": "alice", "is_admin": True},
        )

        listed = self.client.get("/api/v1/admin/apps", headers=self.headers)
        self.assertEqual(listed.status_code, 200)
        apps = listed.get_json()["apps"]
        self.assertNotIn("moengine-console", {item["id"] for item in apps})
        gptweb = next(item for item in apps if item["id"] == "gptweb")
        self.assertEqual(
            set(gptweb),
            {"id", "display_name", "loaded_at", "commit_id", "commit_message"},
        )
        self.assertIsInstance(gptweb["commit_id"], str)
        self.assertIsInstance(gptweb["commit_message"], str)
        localtest = next(item for item in apps if item["id"] == "localtest")
        self.assertIsNone(localtest["commit_id"])
        self.assertIsNone(localtest["commit_message"])

        reloaded = self.client.post(
            "/api/v1/admin/apps/gptweb/reload", headers=self.headers
        )
        self.assertEqual(reloaded.status_code, 200)
        self.assertGreaterEqual(reloaded.get_json()["app"]["loaded_at"], gptweb["loaded_at"])

        detected = self.client.post(
            "/api/v1/admin/apps/detect", headers=self.headers
        )
        self.assertEqual(detected.status_code, 200)
        self.assertIn("gptweb", detected.get_json()["changes"]["unchanged"])

        invalid_install = self.client.post(
            "/api/v1/admin/apps/install",
            headers=self.headers,
            json={"repository_url": "file:///tmp/app"},
        )
        self.assertEqual(invalid_install.status_code, 400)
        install = self.client.post(
            "/api/v1/admin/apps/install",
            headers=self.headers,
            json={"repository_url": "https://github.com/example/new-app"},
        )
        self.assertEqual(install.status_code, 202)
        self.assertTrue(install.get_json()["flow_id"].startswith("install-"))

    def test_admin_account_auth_link_registers_or_changes_password(self) -> None:
        self.assertEqual(
            self.client.post("/api/v1/admin/account-auth-codes").status_code, 401
        )
        created = self.client.post(
            "/api/v1/admin/account-auth-codes", headers=self.headers
        )
        self.assertEqual(created.status_code, 200)
        payload = created.get_json()
        self.assertTrue(payload["url"].startswith("http://app.localhost:4532/auth/account#code=nea_"))
        code = payload["url"].split("#code=", 1)[1]

        checked = self.client.post(
            "/api/v1/auth/account-auth-code/check",
            json={"code": code, "username": "bob"},
        )
        self.assertEqual(checked.get_json(), {"user_exists": False})
        consumed = self.client.post(
            "/api/v1/auth/account-auth-code/consume",
            json={"code": code, "username": "bob", "password": "new-secret"},
        )
        self.assertEqual(consumed.get_json(), {"operation": "registered"})
        self.assertEqual(
            self.client.post(
                "/api/v1/auth/account-auth-code/consume",
                json={"code": code, "username": "carol", "password": "new-secret"},
            ).get_json(),
            {"error": "invalid_code"},
        )

    def test_account_auth_page_does_not_cache_or_refer(self) -> None:
        response = self.client.get("/auth/account")
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.headers["Cache-Control"], "no-store")
        self.assertEqual(response.headers["Referrer-Policy"], "no-referrer")

    def test_reload_flow_starts_from_capability_room_and_streams_result(self) -> None:
        created = self.client.post(
            "/api/v1/admin/apps/gptweb/reload/local", headers=self.headers
        )
        self.assertEqual(created.status_code, 202)
        flow_id = created.get_json()["flow_id"]
        socket = self.app.extensions["socketio"].test_client(
            self.app,
            namespace="/realtime",
            auth={
                "appId": "moengine-console",
                "roomId": flow_id,
                "protocolVersion": 1,
            },
        )
        self.assertTrue(socket.is_connected("/realtime"))
        deadline = time.time() + 3
        events = socket.get_received("/realtime")
        while time.time() < deadline:
            events.extend(socket.get_received("/realtime"))
            if any(
                item["name"] == "app-reload"
                and item["args"][0].get("type") in {"done", "error"}
                for item in events
            ):
                break
            time.sleep(0.01)
        payloads = [item["args"][0] for item in events if item["name"] == "app-reload"]
        self.assertTrue(any(item["type"] == "stage" for item in payloads))
        self.assertTrue(any(item["type"] == "done" for item in payloads))




if __name__ == "__main__":
    unittest.main()
