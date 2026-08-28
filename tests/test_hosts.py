from __future__ import annotations

import json
import tempfile
import time
import unittest
from pathlib import Path

from server.app import create_app
from server.app_base import AppConfig, AppRegistry, Application, HttpContext
from server.config import DEFAULT_PUBLIC_ORIGIN, EngineConfig
from server.hosts import (
    hostname_of,
    parse_host_claim,
    resolve_host_claim,
)
from server.auth import import_user, legacy_password_hash
from tests.helpers import HostBoundClient, PLATFORM_BASE_URL


class HostClaimTests(unittest.TestCase):
    def test_app_config_normalizes_single_host_string(self) -> None:
        config = AppConfig(id="notekit", display_name="Notekit", hosts="notekit")
        self.assertEqual(config.hosts, ("notekit",))

    def test_bare_prefix_resolves_against_app_hostname_suffix(self) -> None:
        self.assertEqual(resolve_host_claim("notekit", "831.moe"), "notekit.831.moe")
        self.assertEqual(resolve_host_claim("notekit", "localhost"), "notekit.localhost")

    def test_full_hostname_is_kept_unchanged(self) -> None:
        self.assertEqual(resolve_host_claim("notes.example.com", "app.localhost"), "notes.example.com")
        self.assertEqual(resolve_host_claim("notes.example.com", "app.831.moe"), "notes.example.com")

    def test_port_case_and_trailing_dot_are_normalized(self) -> None:
        claim = parse_host_claim("Notekit.APP.LOCALHOST.")
        self.assertEqual(claim.hostname, "notekit.app.localhost")
        self.assertFalse(claim.bare)
        ported = parse_host_claim("notekit:4532")
        self.assertEqual(ported.hostname, "notekit")
        self.assertTrue(ported.bare)

    def test_invalid_claims_are_rejected(self) -> None:
        for raw in ("", "  ", "https://notekit", "notekit/path", "notekit?x=1",
                    "notekit#frag", "user@notekit", "user:pass@notekit", "*",
                    "*.app.localhost", ".notekit", "127.0.0.1", "[::1]",
                    "not-ok!.example", "a_b.example", "-bad.example", "bad-.example",
                    "ünïcödé..example"):
            with self.assertRaises(ValueError, msg=raw):
                parse_host_claim(raw)

    def test_idna_domain_is_normalized(self) -> None:
        claim = parse_host_claim("münchen.example")
        self.assertEqual(claim.hostname, "xn--mnchen-3ya.example")

    def test_hostname_of_never_splits_on_colon(self) -> None:
        self.assertEqual(hostname_of("app.localhost:4532"), "app.localhost")
        self.assertEqual(hostname_of("APP.LOCALHOST."), "app.localhost")
        self.assertEqual(hostname_of("[2001:db8::1]:8080"), "2001:db8::1")
        self.assertEqual(hostname_of(""), "")


class HostRegistryTests(unittest.TestCase):
    def test_registry_accepts_single_host_string(self) -> None:
        registry = AppRegistry(
            platform_hostname="app.831.moe",
            app_hostname_suffix="831.moe",
        )
        application = Application(
            AppConfig(id="notes", display_name="Notes", hosts="notes")
        )
        registry.register(application)
        self.assertIs(registry.app_for_host("notes.831.moe"), application)

    def test_registry_separates_platform_host_from_app_suffix(self) -> None:
        registry = AppRegistry(
            platform_hostname="app.831.moe",
            app_hostname_suffix="831.moe",
        )
        application = Application(AppConfig(id="notes", display_name="Notes", hosts=("notes",)))
        registry.register(application)
        self.assertIs(registry.app_for_host("notes.831.moe"), application)
        self.assertIsNone(registry.app_for_host("notes.app.831.moe"))

    def test_registry_indexes_hosts_by_app(self) -> None:
        registry = AppRegistry(platform_hostname="app.localhost")
        first = Application(AppConfig(id="a", display_name="A", hosts=("a",)))
        registry.register(first)
        self.assertIs(registry.app_for_host("a.app.localhost"), first)
        self.assertIsNone(registry.app_for_host("unclaimed.app.localhost"))

    def test_duplicate_claim_fails_at_startup(self) -> None:
        registry = AppRegistry(platform_hostname="app.localhost")
        registry.register(Application(AppConfig(id="a", display_name="A", hosts=("a",))))
        with self.assertRaises(ValueError):
            registry.register(Application(AppConfig(id="b", display_name="B", hosts=("a",))))

    def test_platform_hostname_claim_is_rejected(self) -> None:
        registry = AppRegistry(platform_hostname="app.localhost")
        with self.assertRaises(ValueError):
            registry.register(Application(
                AppConfig(id="evil", display_name="Evil", hosts=("app.localhost",))
            ))

    def test_bare_app_claim_cannot_take_platform_hostname(self) -> None:
        registry = AppRegistry(
            platform_hostname="app.831.moe",
            app_hostname_suffix="831.moe",
        )
        with self.assertRaises(ValueError):
            registry.register(Application(
                AppConfig(id="evil", display_name="Evil", hosts=("app",))
            ))

    def test_duplicate_within_same_app_is_deduplicated(self) -> None:
        registry = AppRegistry(platform_hostname="app.localhost")
        registry.register(Application(
            AppConfig(id="a", display_name="A", hosts=("a", "a.app.localhost"))
        ))
        self.assertIsNotNone(registry.app_for_host("a.app.localhost"))

    def test_registry_requires_platform_hostname_for_claims(self) -> None:
        registry = AppRegistry()
        with self.assertRaises(ValueError):
            registry.register(Application(AppConfig(id="a", display_name="A", hosts=("a",))))
        registry.register(Application(AppConfig(id="plain", display_name="Plain")))


class PublicOriginTests(unittest.TestCase):
    def test_local_origin_is_accepted(self) -> None:
        config = EngineConfig(data_dir=Path("data"), public_origin="http://app.localhost:4532")
        self.assertEqual(config.public_origin, "http://app.localhost:4532")
        self.assertEqual(config.platform_hostname, "app.localhost")
        self.assertEqual(config.app_hostname_suffix, "localhost")
        self.assertEqual(config.api_base_url, "http://app.localhost:4532")
        self.assertEqual(config.sso_login_url, "http://app.localhost:4532/auth/sso")

    def test_trailing_slash_is_normalized(self) -> None:
        config = EngineConfig(data_dir=Path("data"), public_origin="https://app.831.moe/")
        self.assertEqual(config.public_origin, "https://app.831.moe")
        self.assertEqual(config.platform_hostname, "app.831.moe")
        self.assertEqual(config.app_hostname_suffix, "831.moe")

    def test_invalid_origins_are_rejected(self) -> None:
        for raw in ("", "app.831.moe", "ftp://app.831.moe", "http://app.831.moe",
                    "https://app.831.moe/console", "https://app.831.moe?x=1",
                    "https://app.831.moe#frag", "https://user@app.831.moe"):
            with self.assertRaises(ValueError, msg=raw):
                EngineConfig(data_dir=Path("data"), public_origin=raw)

    def test_for_data_dir_reads_public_origin_from_config_json(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            data_dir = Path(directory) / "data"
            data_dir.mkdir()
            (data_dir.parent / "config.json").write_text(
                '{"public_origin": "https://app.831.moe", "app_hostname_suffix": "apps.example", "wechat_token": "tok"}',
                encoding="utf-8",
            )
            config = EngineConfig.for_data_dir(data_dir)
            self.assertEqual(config.public_origin, "https://app.831.moe")
            self.assertEqual(config.app_hostname_suffix, "apps.example")
            self.assertEqual(config.channel_config.get("wechat_token"), "tok")
            self.assertNotIn("public_origin", config.channel_config)
            self.assertNotIn("app_hostname_suffix", config.channel_config)

    def test_for_data_dir_reads_admin_user_id_array(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            data_dir = Path(directory) / "data"
            data_dir.mkdir()
            (data_dir.parent / "config.json").write_text(
                '{"admin_user_ids": [1, 7], "wechat_token": "tok"}',
                encoding="utf-8",
            )
            config = EngineConfig.for_data_dir(data_dir)
            self.assertEqual(config.admin_user_ids, frozenset({1, 7}))
            self.assertNotIn("admin_user_ids", config.channel_config)

    def test_invalid_admin_user_ids_are_rejected(self) -> None:
        for value in ("1", [0], [-1], [True], ["1"]):
            with self.subTest(value=value), tempfile.TemporaryDirectory() as directory:
                data_dir = Path(directory) / "data"
                data_dir.mkdir()
                (data_dir.parent / "config.json").write_text(
                    json.dumps({"admin_user_ids": value}), encoding="utf-8"
                )
                with self.assertRaises(ValueError):
                    EngineConfig.for_data_dir(data_dir)


class HostDispatchTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        config = EngineConfig(data_dir=Path(self.temporary_directory.name))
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

    def register_handler_app(self, app_id: str, hosts: tuple[str, ...]) -> Application:
        marker = f"handler-{app_id}"

        def handler(context: HttpContext) -> str:
            return f"{marker}:{context.host}:{context.request.path}"

        application = Application(
            AppConfig(id=app_id, display_name=app_id.title(), hosts=hosts)
        )
        application.http(handler)
        self.app.extensions["app_registry"].register(application)
        return application

    def test_platform_hostname_still_serves_platform_routes(self) -> None:
        response = self.client.get("/health")
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.get_json(), {"status": "ok"})
        self.assertIn("MoEngine", self.client.get("/console/").get_data(as_text=True))

    def test_claimed_bare_prefix_routes_to_handler(self) -> None:
        self.register_handler_app("static-app", ("static-app",))
        response = self.client.get(
            "/v2/index.html",
            headers={"Host": "static-app.localhost:4532"},
        )
        self.assertEqual(response.status_code, 200)
        self.assertEqual(
            response.get_data(as_text=True),
            "handler-static-app:static-app.localhost:/v2/index.html",
        )

    def test_claimed_full_hostname_routes_to_handler(self) -> None:
        self.register_handler_app("custom", ("notes.example.com",))
        response = self.client.get(
            "/", headers={"Host": "notes.example.com"}
        )
        self.assertEqual(response.status_code, 200)
        self.assertIn("handler-custom:notes.example.com", response.get_data(as_text=True))

    def test_unknown_host_returns_421(self) -> None:
        response = self.client.get("/", headers={"Host": "evil.example"})
        self.assertEqual(response.status_code, 421)
        self.assertEqual(response.get_json(), {"error": "misdirected_request"})

    def test_platform_api_is_not_reachable_on_app_hostname(self) -> None:
        self.register_handler_app("static-app", ("static-app",))
        response = self.client.get(
            "/api/v1/auth/me",
            headers={"Host": "static-app.localhost:4532"},
        )
        self.assertNotEqual(response.status_code, 401)
        self.assertIn(
            "handler-static-app:", response.get_data(as_text=True)
        )

    def test_claimed_host_without_handler_returns_404(self) -> None:
        application = Application(
            AppConfig(id="bare", display_name="Bare", hosts=("bare",))
        )
        self.app.extensions["app_registry"].register(application)
        response = self.client.get("/anything", headers={"Host": "bare.localhost:4532"})
        self.assertEqual(response.status_code, 404)

    def test_cors_uses_current_registry_origins(self) -> None:
        registry = self.app.extensions["app_registry"]
        original = Application(AppConfig(
            id="cors-test", display_name="CORS", origins=("https://old.example",)
        ))
        registry.register(original)
        old_response = self.client.get(
            "/health", headers={"Origin": "https://old.example"}
        )
        self.assertEqual(
            old_response.headers.get("Access-Control-Allow-Origin"),
            "https://old.example",
        )

        registry.replace("cors-test", Application(AppConfig(
            id="cors-test", display_name="CORS", origins=("https://new.example",)
        )))
        removed_response = self.client.get(
            "/health", headers={"Origin": "https://old.example"}
        )
        new_response = self.client.get(
            "/health", headers={"Origin": "https://new.example"}
        )
        self.assertIsNone(removed_response.headers.get("Access-Control-Allow-Origin"))
        self.assertEqual(
            new_response.headers.get("Access-Control-Allow-Origin"),
            "https://new.example",
        )

    def test_bootstrap_urls_always_come_from_public_origin(self) -> None:
        login = self.client.post(
            "/api/v1/auth/login",
            json={"app_id": "notekit", "username": "alice", "password": "secret"},
        )
        bootstrap = login.get_json()["bootstrap"]["engine"]
        self.assertEqual(bootstrap["api_base_url"], PLATFORM_BASE_URL)
        self.assertEqual(bootstrap["sso_login_url"], f"{PLATFORM_BASE_URL}/auth/sso")

    def test_sso_cookie_has_no_domain_attribute(self) -> None:
        response = self.client.get(
            "/auth/sso",
            query_string={
                "app_id": "notekit",
                "callback_url": "http://localhost:3000/v2/bootstrap.html",
                "state": "state-1",
            },
        )
        self.assertEqual(response.status_code, 200)
        set_cookie = response.headers.get("Set-Cookie", "")
        self.assertIn("moengine_sso=", set_cookie)
        self.assertNotIn("Domain=", set_cookie)


class NoteKitStaticHostTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        config = EngineConfig(data_dir=Path(self.temporary_directory.name))
        self.app = create_app(config)
        self.app.testing = True
        self.client = HostBoundClient(self.app.test_client())

    def tearDown(self) -> None:
        self.temporary_directory.cleanup()

    def test_notekit_serves_static_site_on_claimed_hosts(self) -> None:
        for host in ("notekit.localhost:4532", "n.831.moe"):
            root = self.client.get("/", headers={"Host": host})
            self.assertEqual(root.status_code, 308, host)
            self.assertEqual(root.headers["Location"], "/v2/")
            home = self.client.get("/v2/", headers={"Host": host})
            self.assertEqual(home.status_code, 200, host)
            self.assertIn("text/html", home.content_type)
            api = self.client.get("/api/v1/auth/me", headers={"Host": host})
            self.assertNotEqual(api.status_code, 401, host)

    def test_notekit_legacy_share_routes_redirect_into_spa(self) -> None:
        for host in ("notekit.localhost:4532", "n.831.moe"):
            for path, expected in (
                ("/share?shareId=1-root-node", "/v2/?share=1-root-node"),
                ("/share/1-root-node", "/v2/?share=1-root-node"),
            ):
                response = self.client.get(path, headers={"Host": host})
                self.assertEqual(response.status_code, 308, (host, path))
                self.assertEqual(response.headers["Location"], expected)
            self.assertEqual(
                self.client.get("/share", headers={"Host": host}).headers["Location"],
                "/v2/",
            )


if __name__ == "__main__":
    unittest.main()
