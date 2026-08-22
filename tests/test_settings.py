from __future__ import annotations

import unittest

from server.settings import SettingError, UserSettingsStore
from tests.helpers import TemporaryDatabase


class UserSettingsTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = TemporaryDatabase()
        self.temporary.add_user()

    def tearDown(self) -> None:
        self.temporary.close()

    def test_default_timezone_when_unset(self) -> None:
        store = UserSettingsStore(self.temporary.database, default_timezone="Asia/Shanghai")
        self.assertEqual(store.get_timezone_name(1), "Asia/Shanghai")

    def test_set_and_read_roundtrip(self) -> None:
        store = UserSettingsStore(self.temporary.database, default_timezone="UTC")
        store.set_timezone(1, "America/Los_Angeles")
        self.assertEqual(store.get_timezone_name(1), "America/Los_Angeles")
        self.assertEqual(str(store.get_timezone(1)), "America/Los_Angeles")

    def test_invalid_timezone_is_rejected(self) -> None:
        store = UserSettingsStore(self.temporary.database, default_timezone="UTC")
        with self.assertRaises(SettingError):
            store.set_timezone(1, "Mars/Olympus")

    def test_invalid_default_falls_back_to_utc(self) -> None:
        store = UserSettingsStore(self.temporary.database, default_timezone="Bad/Zone")
        self.assertEqual(store.get_timezone_name(1), "UTC")

    def test_override_then_delete_user_cascades(self) -> None:
        store = UserSettingsStore(self.temporary.database, default_timezone="UTC")
        store.set_timezone(1, "Asia/Tokyo")
        with self.temporary.database.transaction() as connection:
            connection.execute("DELETE FROM users WHERE id = 1")
        self.assertEqual(store.get_timezone_name(1), "UTC")


if __name__ == "__main__":
    unittest.main()
