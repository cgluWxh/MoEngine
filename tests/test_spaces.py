from __future__ import annotations

import unittest

from server.grants import AccessGrantStore
from server.records import AccessDenied, RecordStore, RecordWrite
from server.spaces import SpaceNotFound, SpaceStore
from tests.helpers import TemporaryDatabase


class SpaceStoreTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = TemporaryDatabase()
        self.temporary.add_user()
        self.spaces = SpaceStore(self.temporary.database, AccessGrantStore())

    def tearDown(self) -> None:
        self.temporary.close()

    def test_create_anonymous_paste_space(self) -> None:
        item = self.spaces.create_anonymous(app_id="notekit", kind="paste")
        self.assertTrue(item["id"].startswith("paste:"))
        self.assertIsNone(item["owner_user_id"])
        self.assertEqual(item["access_mode"], "public_rw")
        self.assertFalse(item["enumerable"])
        self.assertTrue(item["public_key"])
        self.assertNotEqual(item["id"], self.spaces.create_anonymous(app_id="notekit", kind="paste")["id"])

    def test_get_reads_back_anonymous_paste_space(self) -> None:
        item = self.spaces.create_anonymous(app_id="notekit", kind="paste")
        got = self.spaces.get(app_id="notekit", principal_user_id=None, space_id=item["id"])
        self.assertEqual(got["id"], item["id"])
        self.assertFalse(got["enumerable"])
        self.assertEqual(got["access_mode"], "public_rw")

    def test_get_unknown_space_raises(self) -> None:
        with self.assertRaises(SpaceNotFound):
            self.spaces.get(app_id="notekit", principal_user_id=None, space_id="paste:nope")

    def test_get_private_space_requires_owner(self) -> None:
        records = RecordStore(self.temporary.database)
        records.sync(
            app_id="notekit",
            principal_user_id=1,
            space_id=None,
            cursor=0,
            limit=10,
            items=(RecordWrite("kv", "main", "a", 1),),
        )
        with self.assertRaises(AccessDenied):
            self.spaces.get(app_id="notekit", principal_user_id=None, space_id="user:1")
        self.spaces.get(app_id="notekit", principal_user_id=1, space_id="user:1")


if __name__ == "__main__":
    unittest.main()
