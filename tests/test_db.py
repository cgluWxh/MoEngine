from __future__ import annotations

import sqlite3
import tempfile
import unittest
from pathlib import Path

from server.db import Database


class DatabaseUpgradeTests(unittest.TestCase):
    def test_existing_files_table_gets_deleted_at_before_deleted_index(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "engine.db"
            connection = sqlite3.connect(path)
            connection.execute(
                """
                CREATE TABLE files (
                    id TEXT PRIMARY KEY, created_by_app_id TEXT NOT NULL,
                    owner_user_id INTEGER NOT NULL, uploaded_by_user_id INTEGER,
                    space_id TEXT NOT NULL, storage_backend TEXT NOT NULL,
                    storage_key TEXT NOT NULL, legacy_path TEXT,
                    original_name TEXT NOT NULL, extension TEXT,
                    mime_type TEXT NOT NULL, size_bytes INTEGER NOT NULL,
                    hash_algorithm TEXT NOT NULL, content_hash TEXT NOT NULL,
                    width INTEGER, height INTEGER, created_at INTEGER NOT NULL,
                    modified_at INTEGER, source_created_at INTEGER,
                    source_modified_at INTEGER, imported_at INTEGER,
                    metadata_json TEXT NOT NULL DEFAULT '{}',
                    status INTEGER NOT NULL DEFAULT 0,
                    UNIQUE(owner_user_id, storage_backend, storage_key)
                )
                """
            )
            connection.commit()
            connection.close()

            Database(path).initialize()

            connection = sqlite3.connect(path)
            columns = {row[1] for row in connection.execute("PRAGMA table_info(files)")}
            indexes = {row[1] for row in connection.execute("PRAGMA index_list(files)")}
            connection.close()
            self.assertIn("deleted_at", columns)
            self.assertIn("idx_files_deleted", indexes)

    def test_existing_jobs_table_gets_source_columns_before_source_index(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "engine.db"
            connection = sqlite3.connect(path)
            connection.execute(
                """
                CREATE TABLE jobs (
                    id TEXT PRIMARY KEY, app_id TEXT NOT NULL,
                    handler_name TEXT NOT NULL, owner_user_id INTEGER,
                    schedule_type TEXT NOT NULL, schedule_json TEXT NOT NULL,
                    payload_json TEXT NOT NULL, next_run_at INTEGER,
                    enabled INTEGER NOT NULL DEFAULT 1, running_since INTEGER,
                    last_run_at INTEGER, last_result_json TEXT,
                    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
                )
                """
            )
            connection.commit()
            connection.close()

            Database(path).initialize()

            connection = sqlite3.connect(path)
            columns = {row[1] for row in connection.execute("PRAGMA table_info(jobs)")}
            indexes = {row[1] for row in connection.execute("PRAGMA index_list(jobs)")}
            connection.close()
            self.assertIn("source_key", columns)
            self.assertIn("source_slot", columns)
            self.assertIn("idx_jobs_source", indexes)


if __name__ == "__main__":
    unittest.main()
