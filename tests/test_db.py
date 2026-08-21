from __future__ import annotations

import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

from server.db import Database


class DatabaseUpgradeTests(unittest.TestCase):
    def test_deprecated_share_tables_migrate_into_spaces_records_and_grants(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "engine.db"
            database = Database(path)
            database.initialize()
            with database.transaction() as connection:
                connection.execute(
                    "INSERT INTO users(id,username,password_hash,created_at) VALUES (1,'alice','x',1)"
                )
                connection.executescript(
                    """
                    CREATE TABLE shares(app_id TEXT,id TEXT,owner_user_id INTEGER,root_key TEXT,
                      metadata_json TEXT,created_at INTEGER,updated_at INTEGER,PRIMARY KEY(app_id,id));
                    CREATE TABLE share_records(app_id TEXT,share_id TEXT,record_key TEXT,
                      value_json TEXT,sort_order INTEGER,PRIMARY KEY(app_id,share_id,record_key));
                    CREATE TABLE share_files(app_id TEXT,share_id TEXT,file_id TEXT,created_at INTEGER,
                      PRIMARY KEY(app_id,share_id,file_id));
                    INSERT INTO shares VALUES('notekit','1-root',1,'root','{"title":"Shared"}',1,2);
                    INSERT INTO share_records VALUES('notekit','1-root','root','{"ky":"root"}',0);
                    """
                )

            database.initialize()

            with database.reading() as connection:
                tables = {row["name"] for row in connection.execute(
                    "SELECT name FROM sqlite_master WHERE type='table'"
                )}
                space = connection.execute(
                    "SELECT * FROM spaces WHERE app_id='notekit' AND public_key='1-root'"
                ).fetchone()
                record = connection.execute(
                    "SELECT value_json FROM records WHERE app_id='notekit' AND space_id='share:1-root'"
                ).fetchone()
                grant = connection.execute(
                    "SELECT purpose FROM access_grants WHERE app_id='notekit'"
                ).fetchone()
            self.assertNotIn("shares", tables)
            self.assertEqual(space["access_mode"], "public_read")
            self.assertEqual(record["value_json"], '{"ky":"root"}')
            self.assertEqual(grant["purpose"], "share")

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
            self.assertIn("object_id", columns)
            self.assertIn("idx_files_deleted", indexes)
            self.assertIn("idx_files_object", indexes)

    def test_share_preview_metadata_is_normalized_to_title(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "engine.db"
            database = Database(path)
            database.initialize()
            with database.transaction() as connection:
                connection.execute(
                    "INSERT INTO users(id,username,password_hash,created_at) "
                    "VALUES (1,'alice','x',1)"
                )
                connection.execute(
                    """
                    INSERT INTO spaces(
                        app_id,id,owner_user_id,access_mode,public_key,
                        metadata_json,created_at,updated_at
                    ) VALUES ('notekit','share:1-root',1,'public_read','1-root',
                        '{"root_record_key":"root","preview":"Shared title"}',1,1)
                    """
                )

            database.initialize()

            with database.reading() as connection:
                metadata = connection.execute(
                    "SELECT metadata_json FROM spaces WHERE id='share:1-root'"
                ).fetchone()["metadata_json"]
            parsed = json.loads(metadata)
            self.assertEqual(parsed["title"], "Shared title")
            self.assertEqual(parsed["_moengine_kind"], "share")
            self.assertNotIn("preview", parsed)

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
