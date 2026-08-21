from __future__ import annotations

import json
import time
import unittest

from server.records import AccessDenied, RecordStore, RecordWrite
from tests.helpers import TemporaryDatabase


class RecordStoreTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = TemporaryDatabase()
        self.temporary.add_user()
        self.records = RecordStore(self.temporary.database, max_batch_size=10)

    def tearDown(self) -> None:
        self.temporary.close()

    def test_sync_paginates_current_record_versions(self) -> None:
        first = self.records.sync(
            app_id="notekit",
            principal_user_id=1,
            space_id=None,
            cursor=0,
            limit=2,
            items=(
                RecordWrite("db-main", "node", "a", {"ky": "a", "updated": 1}),
                RecordWrite("db-main", "node", "b", {"ky": "b", "updated": 2}),
                RecordWrite("db-main", "node", "c", {"ky": "c", "updated": 3}),
            ),
        )

        self.assertEqual(len(first.saved), 3)
        self.assertEqual([item["key"] for item in first.changes], ["a", "b"])
        self.assertTrue(first.has_more)

        second = self.records.sync(
            app_id="notekit",
            principal_user_id=1,
            space_id="user:1",
            cursor=first.next_cursor,
            limit=2,
            items=(),
        )
        self.assertEqual([item["key"] for item in second.changes], ["c"])
        self.assertFalse(second.has_more)

        updated = self.records.sync(
            app_id="notekit",
            principal_user_id=1,
            space_id="user:1",
            cursor=second.next_cursor,
            limit=2,
            items=(RecordWrite("db-main", "node", "a", {"ky": "a", "updated": 4}),),
        )
        self.assertEqual(len(updated.changes), 1)
        self.assertEqual(updated.changes[0]["value"]["updated"], 4)
        self.assertGreater(updated.changes[0]["server_seq"], second.next_cursor)

    def test_needs_sync_compares_persisted_server_sequence_with_cursor(self) -> None:
        self.assertFalse(
            self.records.needs_sync(
                app_id="notekit",
                principal_user_id=1,
                space_id=None,
                cursor=0,
            )
        )
        page = self.records.sync(
            app_id="notekit",
            principal_user_id=1,
            space_id=None,
            cursor=0,
            limit=10,
            items=(RecordWrite("db-main", "node", "a", {"ky": "a"}),),
        )
        self.assertTrue(
            self.records.needs_sync(
                app_id="notekit",
                principal_user_id=1,
                space_id=None,
                cursor=0,
            )
        )
        self.assertFalse(
            self.records.needs_sync(
                app_id="notekit",
                principal_user_id=1,
                space_id=None,
                cursor=page.next_cursor,
            )
        )

    def test_only_status_minus_two_is_purged(self) -> None:
        self.records.sync(
            app_id="notekit",
            principal_user_id=1,
            space_id=None,
            cursor=0,
            limit=10,
            items=(
                RecordWrite("db-main", "node", "trash", {"status": -1}, status=-1),
                RecordWrite("db-main", "node", "deleted", {"status": -2}, status=-2),
            ),
        )
        future = int(time.time()) + 31 * 86400
        self.assertEqual(self.records.purge_expired_tombstones(now=future), 1)

        with self.temporary.database.reading() as connection:
            rows = connection.execute(
                "SELECT record_key, status FROM records ORDER BY record_key"
            ).fetchall()
        self.assertEqual([(row["record_key"], row["status"]) for row in rows], [("trash", -1)])

    def test_public_read_blocks_anonymous_writes(self) -> None:
        now = int(time.time())
        with self.temporary.database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO spaces(
                    app_id, id, owner_user_id, access_mode,
                    metadata_json, created_at, updated_at
                ) VALUES ('notekit', 'share:test', 1, 'public_read', '{}', ?, ?)
                """,
                (now, now),
            )

        with self.assertRaises(AccessDenied):
            self.records.sync(
                app_id="notekit",
                principal_user_id=None,
                space_id="share:test",
                cursor=0,
                limit=10,
                items=(RecordWrite("share", "node", "a", {}),),
            )

        page = self.records.sync(
            app_id="notekit",
            principal_user_id=None,
            space_id="share:test",
            cursor=0,
            limit=10,
            items=(),
        )
        self.assertEqual(page.changes, ())


if __name__ == "__main__":
    unittest.main()
