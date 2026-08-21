from __future__ import annotations

import unittest

from server.apps.base import AppConfig, AppRegistry, Application, CollectionConfig


class AppRegistryTests(unittest.TestCase):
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


if __name__ == "__main__":
    unittest.main()
