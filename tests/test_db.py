from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from server.db import Database


class DatabaseSchemaTests(unittest.TestCase):
    def test_fresh_database_uses_final_file_object_schema(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            database = Database(Path(directory) / "engine.db")
            database.initialize()
            with database.reading() as connection:
                file_columns = {
                    row["name"] for row in connection.execute("PRAGMA table_info(files)")
                }
                object_columns = {
                    row["name"]
                    for row in connection.execute("PRAGMA table_info(file_objects)")
                }
                file_indexes = {
                    row["name"] for row in connection.execute("PRAGMA index_list(files)")
                }
                preference_columns = {
                    row["name"]
                    for row in connection.execute(
                        "PRAGMA table_info(notification_endpoint_preferences)"
                    )
                }

        self.assertIn("object_id", file_columns)
        self.assertIn("legacy_path", file_columns)
        self.assertNotIn("storage_key", file_columns)
        self.assertNotIn("content_hash", file_columns)
        self.assertIn("storage_key", object_columns)
        self.assertIn("content_hash", object_columns)
        self.assertNotIn("owner_user_id", object_columns)
        self.assertIn("idx_files_object", file_indexes)
        self.assertIn("idx_files_deleted", file_indexes)
        self.assertEqual(
            preference_columns,
            {"user_id", "app_id", "endpoint_id", "enabled", "updated_at"},
        )


if __name__ == "__main__":
    unittest.main()
