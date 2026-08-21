from __future__ import annotations

import time
import unittest
from io import BytesIO
from pathlib import Path

from werkzeug.datastructures import FileStorage

from server.files import FileStore
from server.records import AccessDenied, RecordStore
from tests.helpers import TemporaryDatabase


class FileStoreTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = TemporaryDatabase()
        self.temporary.add_user()
        self.data_dir = self.temporary.path.parent
        self.records = RecordStore(self.temporary.database)
        self.files = FileStore(self.temporary.database, self.data_dir, self.records)

    def tearDown(self) -> None:
        self.temporary.close()

    def upload(self, content: bytes, name: str):
        return self.files.upload(
            app_id="notekit",
            principal_user_id=1,
            space_id=None,
            upload=FileStorage(stream=BytesIO(content), filename=name),
        )

    def test_duplicate_content_reuses_one_physical_object(self) -> None:
        first = self.upload(b"same bytes", "first.txt")
        second = self.upload(b"same bytes", "second.txt")

        self.assertNotEqual(first["id"], second["id"])
        self.assertEqual(first["original_name"], "first.txt")
        self.assertEqual(second["original_name"], "second.txt")
        with self.temporary.database.reading() as connection:
            object_count = connection.execute(
                "SELECT count(*) FROM file_objects"
            ).fetchone()[0]
            object_row = connection.execute("SELECT storage_key FROM file_objects").fetchone()
        self.assertEqual(object_count, 1)
        self.assertEqual((self.data_dir / object_row["storage_key"]).read_bytes(), b"same bytes")

    def test_duplicate_content_is_shared_across_users_without_sharing_file_access(self) -> None:
        self.temporary.add_user(user_id=2, username="bob")
        first = self.upload(b"global bytes", "alice.txt")
        second = self.files.upload(
            app_id="notekit",
            principal_user_id=2,
            space_id=None,
            upload=FileStorage(stream=BytesIO(b"global bytes"), filename="bob.txt"),
        )

        self.assertNotEqual(first["id"], second["id"])
        self.assertEqual(first["owner_user_id"], 1)
        self.assertEqual(second["owner_user_id"], 2)
        with self.temporary.database.reading() as connection:
            self.assertEqual(connection.execute("SELECT count(*) FROM file_objects").fetchone()[0], 1)
            object_ids = {
                row["object_id"] for row in connection.execute("SELECT object_id FROM files")
            }
        self.assertEqual(len(object_ids), 1)
        with self.assertRaises(AccessDenied):
            self.files.get(
                app_id="notekit",
                principal_user_id=1,
                file_id=second["id"],
                wants_write=False,
            )

    def test_cleanup_waits_30_days_and_keeps_shared_object_until_last_reference(self) -> None:
        first = self.upload(b"same bytes", "first.txt")
        second = self.upload(b"same bytes", "second.txt")
        now = int(time.time())
        self.files.delete(app_id="notekit", principal_user_id=1, file_id=first["id"])
        with self.temporary.database.transaction() as connection:
            connection.execute(
                "UPDATE files SET deleted_at=? WHERE id=?", (now - 31 * 86400, first["id"])
            )

        self.assertEqual(self.files.purge_expired_tombstones(now=now), 1)
        path, _ = self.files.content_path(
            app_id="notekit", principal_user_id=1, file_id=second["id"]
        )
        self.assertTrue(path.is_file())
        with self.temporary.database.reading() as connection:
            self.assertEqual(connection.execute("SELECT count(*) FROM file_objects").fetchone()[0], 1)

        self.files.delete(app_id="notekit", principal_user_id=1, file_id=second["id"])
        self.assertEqual(self.files.purge_expired_tombstones(now=now + 29 * 86400), 0)
        self.assertEqual(self.files.purge_expired_tombstones(now=now + 31 * 86400), 1)
        self.assertFalse(path.exists())
        with self.temporary.database.reading() as connection:
            self.assertEqual(connection.execute("SELECT count(*) FROM file_objects").fetchone()[0], 0)


if __name__ == "__main__":
    unittest.main()
