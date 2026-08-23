from __future__ import annotations

import importlib
import sys
import tempfile
import unittest
import uuid
from pathlib import Path
from unittest import mock

from server.app_base import AppConfig, AppRegistry, Application, CollectionConfig
from server.app_registry import AppHotReloader, AppReloadError, _read_revision


class AppRegistryTests(unittest.TestCase):
    def test_revision_does_not_inherit_parent_git_repository(self) -> None:
        with tempfile.TemporaryDirectory(dir=Path.cwd()) as directory:
            app_dir = Path(directory)
            with mock.patch("server.app_registry.subprocess.run") as run:
                self.assertIsNone(_read_revision(app_dir))
            run.assert_not_called()

    def test_python_only_application_can_have_config_without_functions(self) -> None:
        application = Application(
            AppConfig(
                id="bookmarks",
                display_name="Bookmarks",
                origins=("https://example.github.io",),
                collections=(CollectionConfig(name="items"),),
            )
        )
        registry = AppRegistry()
        registry.register(application)

        self.assertIs(registry.get("bookmarks"), application)
        self.assertEqual(application.actions, {})
        self.assertEqual(application.jobs, {})
        self.assertEqual(application.display_name, "Bookmarks")

    def test_actions_and_jobs_are_explicitly_registered(self) -> None:
        application = Application(AppConfig(id="notekit", display_name="Notekit"))

        @application.action("note.rpost")
        def action(context, payload):
            return payload

        @application.job("reminder.fire")
        def job(context, payload):
            return payload

        self.assertIs(application.actions["note.rpost"].handler, action)
        self.assertIs(application.jobs["reminder.fire"], job)

    def test_callback_origin_must_be_registered(self) -> None:
        with self.assertRaises(ValueError):
            AppConfig(
                id="bookmarks",
                display_name="Bookmarks",
                origins=("https://app.example",),
                callback_urls=("https://attacker.example/callback",),
            )

    def test_replace_atomically_updates_hosts_and_origins(self) -> None:
        registry = AppRegistry(platform_hostname="app.localhost")
        original = Application(AppConfig(
            id="notes", display_name="Notes", hosts=("old",),
            origins=("https://old.example",),
        ))
        replacement = Application(AppConfig(
            id="notes", display_name="Notes v2", hosts=("new",),
            origins=("https://new.example",),
        ))
        registry.register(original)

        original_loaded_at = registry.loaded_at("notes")
        with mock.patch("server.app_base.time.time", return_value=original_loaded_at + 5):
            self.assertIs(registry.replace("notes", replacement), original)
        self.assertIsNone(registry.app_for_host("old.app.localhost"))
        self.assertIs(registry.app_for_host("new.app.localhost"), replacement)
        self.assertFalse(registry.is_origin_allowed("https://old.example"))
        self.assertTrue(registry.is_origin_allowed("https://new.example"))
        self.assertEqual(registry.loaded_at("notes"), original_loaded_at + 5)

    def test_failed_replace_preserves_previous_snapshot(self) -> None:
        registry = AppRegistry(platform_hostname="app.localhost")
        first = Application(AppConfig(id="first", display_name="First", hosts=("one",)))
        second = Application(AppConfig(id="second", display_name="Second", hosts=("two",)))
        registry.register(first)
        registry.register(second)

        with self.assertRaises(ValueError):
            registry.replace(
                "first",
                Application(AppConfig(id="first", display_name="Conflict", hosts=("two",))),
            )

        self.assertIs(registry.get("first"), first)
        self.assertIs(registry.app_for_host("one.app.localhost"), first)
        self.assertIs(registry.app_for_host("two.app.localhost"), second)


class AppHotReloaderTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary_directory.name)
        self.top_package = f"reload_fixture_{uuid.uuid4().hex}"
        self.module_name = f"{self.top_package}.demo"
        (self.root / self.top_package / "demo").mkdir(parents=True)
        (self.root / self.top_package / "__init__.py").write_text("", encoding="utf-8")
        self._write_version("old")
        sys.path.insert(0, str(self.root))
        module = importlib.import_module(self.module_name)
        self.registry = AppRegistry()
        self.registry.register(module.app, module_name=self.module_name)
        self.events: list[str] = []
        self.reloader = AppHotReloader(
            self.registry,
            {"events": self.events},
            apps_dir=self.root / self.top_package,
            package_root=self.top_package,
        )

    def tearDown(self) -> None:
        sys.path.remove(str(self.root))
        prefix = f"{self.top_package}."
        for name in list(sys.modules):
            if name == self.top_package or name.startswith(prefix):
                del sys.modules[name]
        self.temporary_directory.cleanup()

    def _write_version(self, value: str, *, broken: bool = False) -> None:
        package = self.root / self.top_package / "demo"
        (package / "app.py").write_text("# discovery marker\n", encoding="utf-8")
        helper = "this is not valid python !" if broken else f"VALUE = {value!r}\n"
        (package / "helper.py").write_text(helper, encoding="utf-8")
        (package / "__init__.py").write_text(
            "from server.app_base import AppConfig, Application\n"
            "from .helper import VALUE\n"
            "def lifecycle(name):\n"
            "    return lambda services: services['events'].append(f'{name}:{VALUE}')\n"
            "app = Application(AppConfig(id='reloadable', display_name=VALUE),\n"
            "    prepare=lifecycle('prepare'), activate=lifecycle('activate'),\n"
            "    deactivate=lifecycle('deactivate'))\n"
            "@app.action('value')\n"
            "def value(context, payload):\n"
            "    return VALUE\n",
            encoding="utf-8",
        )

    def test_reload_reimports_submodules_and_runs_lifecycle(self) -> None:
        original = self.registry.get("reloadable")
        original_generation = self.registry.loaded_at("reloadable")
        realtime = mock.Mock()
        self.reloader.services["realtime"] = realtime
        self._write_version("new-version")

        result = self.reloader.reload("reloadable")

        current = self.registry.get("reloadable")
        self.assertIs(result.previous, original)
        self.assertIs(result.current, current)
        self.assertEqual(current.display_name, "new-version")
        self.assertEqual(current.actions["value"].handler(None, {}), "new-version")
        self.assertEqual(
            self.events,
            ["prepare:new-version", "activate:new-version", "deactivate:old"],
        )
        realtime.disconnect_app.assert_called_once_with(
            "reloadable", generation=original_generation, reason="app_reload"
        )

    def test_failed_reload_restores_modules_and_registry(self) -> None:
        original = self.registry.get("reloadable")
        original_module = sys.modules[self.module_name]
        self._write_version("broken-version", broken=True)

        with self.assertRaises(AppReloadError):
            self.reloader.reload("reloadable")

        self.assertIs(self.registry.get("reloadable"), original)
        self.assertIs(sys.modules[self.module_name], original_module)
        self.assertEqual(original.actions["value"].handler(None, {}), "old")
        self.assertEqual(self.events, [])

    def test_git_reload_pulls_runs_optional_hook_then_reloads(self) -> None:
        package = self.root / self.top_package / "demo"
        (package / "MoEngine_reload.sh").write_text("#!/bin/sh\n", encoding="utf-8")
        commands: list[tuple[tuple[str, ...], Path]] = []
        output: list[tuple[str, str]] = []

        def run(command, cwd, emit, deadline, max_output_bytes):
            commands.append((tuple(command), cwd))
            emit(f"ran {' '.join(command)}\n")

        with (
            mock.patch.object(
                self.reloader, "_git_repository_root", return_value=package.resolve()
            ),
            mock.patch.object(self.reloader, "_stream_command", side_effect=run),
        ):
            result = self.reloader.reload_from_git(
                "reloadable", lambda stage, chunk: output.append((stage, chunk))
            )

        self.assertEqual(result.current.id, "reloadable")
        self.assertEqual(commands[0][0], ("git", "pull", "--ff-only"))
        self.assertEqual(
            commands[1][0], ("/bin/sh", str(package.resolve() / "MoEngine_reload.sh"))
        )
        self.assertEqual([stage for stage, _ in output], ["git", "hook"])

    def test_install_from_github_renames_folder_and_registers_only_target(self) -> None:
        output: list[tuple[str, str]] = []

        def clone(command, cwd, emit, deadline, max_output_bytes, **kwargs):
            self.assertEqual(command[0], "git")
            self.assertIn("clone", command)
            self.assertIn("protocol.allow=never", command)
            destination = Path(command[-1])
            (destination / ".git").mkdir()
            (destination / "app.py").write_text("# discovery marker\n", encoding="utf-8")
            (destination / "__init__.py").write_text(
                "from server.app_base import AppConfig, Application\n"
                "app = Application(AppConfig(id='installed', display_name='Installed'))\n",
                encoding="utf-8",
            )
            emit("cloned\n")

        with mock.patch.object(self.reloader, "_stream_command", side_effect=clone):
            result = self.reloader.install_from_github(
                "https://github.com/example/demo",
                lambda stage, chunk: output.append((stage, chunk)),
            )

        self.assertEqual(result.directory.name, "demo_2")
        self.assertEqual(result.module_name, f"{self.top_package}.demo_2")
        self.assertIs(self.registry.get("installed"), result.application)
        self.assertEqual(output[0], ("git", "cloned\n"))
        self.assertEqual(output[1][0], "hook")

    def test_install_rejects_non_github_url(self) -> None:
        with self.assertRaises(AppReloadError):
            self.reloader.install_from_github("file:///tmp/app", lambda *_: None)

    def test_github_url_accepts_dot_git_suffix(self) -> None:
        normalized, repository_name = self.reloader.normalize_github_url(
            "https://github.com/example/my-app.git"
        )
        self.assertEqual(normalized, "https://github.com/example/my-app.git")
        self.assertEqual(repository_name, "my-app")

    def test_detect_app_list_change_adds_and_removes_without_reloading_existing(self) -> None:
        original = self.registry.get("reloadable")
        self._write_version("changed-but-not-reloaded")
        unchanged = self.reloader.detect_app_list_change()
        self.assertEqual(unchanged.unchanged, ("reloadable",))
        self.assertIs(self.registry.get("reloadable"), original)
        self.assertEqual(original.display_name, "old")

        second = self.root / self.top_package / "second"
        second.mkdir()
        (second / "app.py").write_text("# discovery marker\n", encoding="utf-8")
        (second / "__init__.py").write_text(
            "from server.app_base import AppConfig, Application\n"
            "def lifecycle(name):\n"
            "    return lambda services: services['events'].append(f'{name}:second')\n"
            "app = Application(AppConfig(id='second', display_name='Second'),\n"
            "    prepare=lifecycle('prepare'), activate=lifecycle('activate'),\n"
            "    deactivate=lifecycle('deactivate'))\n",
            encoding="utf-8",
        )
        added = self.reloader.detect_app_list_change()
        self.assertEqual(added.added, ("second",))
        self.assertIs(self.registry.get("reloadable"), original)
        self.assertEqual(self.registry.get("second").display_name, "Second")

        (self.root / self.top_package / "demo" / "app.py").unlink()
        removed = self.reloader.detect_app_list_change()
        self.assertEqual(removed.removed, ("reloadable",))
        with self.assertRaises(KeyError):
            self.registry.get("reloadable")
        self.assertNotIn(self.module_name, sys.modules)
        self.assertEqual(
            self.events,
            ["prepare:second", "activate:second", "deactivate:old"],
        )


if __name__ == "__main__":
    unittest.main()
