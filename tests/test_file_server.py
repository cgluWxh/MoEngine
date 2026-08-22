from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from server.app import create_app
from server.app_base import AppConfig, Application
from server.config import EngineConfig
from server.file_server import file_server
from tests.helpers import HostBoundClient


class FileServerTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        base = Path(self.temporary.name)
        self.dist = base / "dist"
        (self.dist / "assets").mkdir(parents=True)
        (self.dist / "sub").mkdir()
        (self.dist / ".well-known").mkdir()
        (self.dist / "index.html").write_text("<h1>home</h1>", encoding="utf-8")
        (self.dist / "sub" / "index.html").write_text("<h1>sub</h1>", encoding="utf-8")
        (self.dist / "assets" / "app-12345678.js").write_text(
            "console.log('app')", encoding="utf-8"
        )
        (self.dist / "sw.js").write_text("self.skipWaiting()", encoding="utf-8")
        (self.dist / "other.txt").write_text("hello", encoding="utf-8")
        (self.dist / ".env").write_text("SECRET=1", encoding="utf-8")
        (self.dist / ".well-known" / "assetlinks.json").write_text("{}", encoding="utf-8")
        (base / "outside.txt").write_text("topsecret", encoding="utf-8")
        (self.dist / "escape").symlink_to(base / "outside.txt")

        config = EngineConfig(data_dir=base / "data")
        self.app = create_app(config)
        self.app.testing = True
        self.registry = self.app.extensions["app_registry"]
        self.client = HostBoundClient(self.app.test_client())

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def register(self, app_id: str, hosts: tuple[str, ...], **options) -> None:
        application = Application(AppConfig(id=app_id, display_name=app_id.title(), hosts=hosts))
        application.http(file_server(root=self.dist, **options))
        self.registry.register(application)

    def host(self, app_id: str) -> str:
        return f"{app_id}.app.localhost:4532"

    def test_get_index_and_head(self) -> None:
        self.register("basic", ("basic",), mount="/v2/", index="index.html")
        response = self.client.get("/v2/", headers={"Host": self.host("basic")})
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.get_data(as_text=True), "<h1>home</h1>")
        head = self.client.head("/v2/", headers={"Host": self.host("basic")})
        self.assertEqual(head.status_code, 200)
        self.assertEqual(head.get_data(as_text=True), "")
        self.assertEqual(head.content_length, len("<h1>home</h1>"))

    def test_directory_request_uses_configured_index_only(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        sub = self.client.get("/v2/sub/", headers={"Host": self.host("basic")})
        self.assertEqual(sub.status_code, 200)
        self.assertEqual(sub.get_data(as_text=True), "<h1>sub</h1>")
        self.assertEqual(
            self.client.get("/v2/sub", headers={"Host": self.host("basic")}).status_code,
            200,
        )
        self.assertEqual(
            self.client.get("/v2/empty", headers={"Host": self.host("basic")}).status_code,
            404,
        )

    def test_no_directory_listing(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        response = self.client.get("/v2/assets/", headers={"Host": self.host("basic")})
        self.assertEqual(response.status_code, 404)
        self.assertNotIn("app-12345678.js", response.get_data(as_text=True))

    def test_root_redirect_to_mount(self) -> None:
        self.register("redir", ("redir",), mount="/v2/", root_redirect=True)
        response = self.client.get("/", headers={"Host": self.host("redir")})
        self.assertEqual(response.status_code, 308)
        self.assertEqual(response.headers["Location"], "/v2/")

    def test_methods_other_than_get_head_return_405(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        for method in ("post", "put", "delete", "patch"):
            response = getattr(self.client, method)("/v2/", headers={"Host": self.host("basic")})
            self.assertEqual(response.status_code, 405, method)

    def test_spa_fallback_only_for_html_navigation(self) -> None:
        self.register("spa", ("spa",), mount="/v2/", spa_fallback="index.html")
        nav = self.client.get(
            "/v2/notes/deep/route",
            headers={"Host": self.host("spa"), "Accept": "text/html"},
        )
        self.assertEqual(nav.status_code, 200)
        self.assertEqual(nav.get_data(as_text=True), "<h1>home</h1>")
        missing_asset = self.client.get(
            "/v2/assets/missing.js",
            headers={"Host": self.host("spa"), "Accept": "*/*"},
        )
        self.assertEqual(missing_asset.status_code, 404)

    def test_no_spa_fallback_when_disabled(self) -> None:
        self.register("no-spa", ("no-spa",), mount="/v2/")
        response = self.client.get(
            "/v2/notes/deep/route",
            headers={"Host": self.host("no-spa"), "Accept": "text/html"},
        )
        self.assertEqual(response.status_code, 404)

    def test_traversal_and_encoding_are_blocked(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        paths = (
            "/v2/../secret",
            "/v2/../../etc/passwd",
            "/v2/%2e%2e/secret",
            "/v2/..%2fsecret",
            "/v2/%2e%2e%2fsecret",
            "/v2/%252e%252e/secret",
            "/v2/..\\secret",
            "/v2/%00",
            "/v2/escape",
            "/v2/escape.txt",
        )
        for path in paths:
            response = self.client.get(path, headers={"Host": self.host("basic")})
            self.assertEqual(response.status_code, 404, path)
            self.assertNotIn("topsecret", response.get_data(as_text=True))

    def test_dotfiles_are_rejected_by_default(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        for path in ("/v2/.env", "/v2/.well-known/assetlinks.json", "/v2/.hidden/x"):
            response = self.client.get(path, headers={"Host": self.host("basic")})
            self.assertEqual(response.status_code, 404, path)

    def test_well_known_can_be_enabled_explicitly(self) -> None:
        self.register("wk", ("wk",), mount="/v2/", allow_well_known=True)
        response = self.client.get(
            "/v2/.well-known/assetlinks.json", headers={"Host": self.host("wk")}
        )
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.get_data(as_text=True), "{}")

    def test_directory_without_index_falls_back_only_for_navigation(self) -> None:
        self.register("spa", ("spa",), mount="/v2/", spa_fallback="index.html")
        nav = self.client.get(
            "/v2/assets/", headers={"Host": self.host("spa"), "Accept": "text/html"}
        )
        self.assertEqual(nav.status_code, 200)
        self.assertEqual(nav.get_data(as_text=True), "<h1>home</h1>")
        asset = self.client.get(
            "/v2/assets/", headers={"Host": self.host("spa"), "Accept": "*/*"}
        )
        self.assertEqual(asset.status_code, 404)

    def test_existing_file_is_served_even_with_html_accept(self) -> None:
        self.register("spa", ("spa",), mount="/v2/", spa_fallback="index.html")
        for path, expected in (
            ("/v2/sw.js", "self.skipWaiting()"),
            ("/v2/other.txt", "hello"),
            ("/v2/sub/", "<h1>sub</h1>"),
        ):
            response = self.client.get(
                path, headers={"Host": self.host("spa"), "Accept": "text/html"}
            )
            self.assertEqual(response.status_code, 200, path)
            self.assertEqual(response.get_data(as_text=True), expected, path)

    def test_etag_if_none_match_returns_304(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        first = self.client.get("/v2/other.txt", headers={"Host": self.host("basic")})
        self.assertEqual(first.status_code, 200)
        etag = first.headers["ETag"]
        second = self.client.get(
            "/v2/other.txt",
            headers={"Host": self.host("basic"), "If-None-Match": etag},
        )
        self.assertEqual(second.status_code, 304)

    def test_range_returns_partial_content(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        response = self.client.get(
            "/v2/other.txt",
            headers={"Host": self.host("basic"), "Range": "bytes=0-2"},
        )
        self.assertEqual(response.status_code, 206)
        self.assertEqual(response.data, b"hel")

    def test_cache_control_by_content_type(self) -> None:
        self.register("basic", ("basic",), mount="/v2/")
        html = self.client.get("/v2/", headers={"Host": self.host("basic")})
        self.assertEqual(html.headers["Cache-Control"], "no-cache")
        sw = self.client.get("/v2/sw.js", headers={"Host": self.host("basic")})
        self.assertEqual(sw.headers["Cache-Control"], "no-cache")
        asset = self.client.get(
            "/v2/assets/app-12345678.js", headers={"Host": self.host("basic")}
        )
        self.assertEqual(
            asset.headers["Cache-Control"], "public, max-age=31536000, immutable"
        )
        plain = self.client.get("/v2/other.txt", headers={"Host": self.host("basic")})
        self.assertEqual(plain.headers["Cache-Control"], "public, max-age=300")

    def test_mount_root_serves_from_domain_root(self) -> None:
        self.register("rooted", ("rooted",), mount="/")
        response = self.client.get("/", headers={"Host": self.host("rooted")})
        self.assertEqual(response.status_code, 200)
        self.assertEqual(response.get_data(as_text=True), "<h1>home</h1>")
        asset = self.client.get(
            "/assets/app-12345678.js", headers={"Host": self.host("rooted")}
        )
        self.assertEqual(asset.status_code, 200)

    def test_broken_root_fails_with_app_id(self) -> None:
        root = Path(self.temporary.name) / "gone"
        root.mkdir()
        application = Application(
            AppConfig(id="broken", display_name="Broken", hosts=("broken",))
        )
        server = file_server(root=root)
        root.rmdir()
        with self.assertRaises(ValueError) as caught:
            application.http(server)
        self.assertIn("broken", str(caught.exception))
        with self.assertRaises(ValueError):
            file_server(root=Path(self.temporary.name) / "missing-dist")


if __name__ == "__main__":
    unittest.main()
