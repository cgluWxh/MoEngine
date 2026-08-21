from __future__ import annotations

import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

from server.migration import LegacyImporter, MigrationError


class LegacyImporterTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary_directory = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary_directory.name)
        self.source = self.root / "data"
        (self.source / "user").mkdir(parents=True)

        connection = sqlite3.connect(self.source / "users.db")
        try:
            connection.execute(
                "CREATE TABLE users(id INTEGER PRIMARY KEY, username TEXT, password TEXT)"
            )
            connection.execute(
                "INSERT INTO users VALUES (1, 'alice', 'legacy-hash')"
            )
            connection.commit()
        finally:
            connection.close()
        connection = sqlite3.connect(self.source / "user" / "1.db")
        try:
            connection.execute(
                """
                CREATE TABLE 'db-1-v2main-node'(
                    ky TEXT PRIMARY KEY, updated INT, data TEXT, status INT
                )
                """
            )
            connection.execute(
                "INSERT INTO 'db-1-v2main-node' VALUES (?, ?, ?, ?)",
                ("a", 100, json.dumps({"ky": "a", "created": 90}), 0),
            )
            connection.commit()
        finally:
            connection.close()

    def tearDown(self) -> None:
        self.temporary_directory.cleanup()

    def test_imports_users_spaces_records_and_sequence(self) -> None:
        target = self.root / "engine.db"
        result = LegacyImporter(source_dir=self.source, target_path=target).run()

        self.assertEqual(result.users, 1)
        self.assertEqual(result.user_records, 1)
        self.assertEqual(result.final_server_seq, 1)
        connection = sqlite3.connect(target)
        try:
            row = connection.execute(
                """
                SELECT space_id, namespace, collection, record_key,
                       server_seq, created_at, synced_at
                FROM records
                """
            ).fetchone()
        finally:
            connection.close()
        self.assertEqual(
            row,
            ("user:1", "db-1-v2main", "node", "a", 1, 90, 100),
        )

    def test_duplicate_numeric_user_database_names_require_explicit_choice(self) -> None:
        duplicate = self.source / "user" / "00001.db"
        connection = sqlite3.connect(duplicate)
        try:
            connection.execute(
                "CREATE TABLE 'db-1-v2main-node'(ky TEXT PRIMARY KEY, updated INT, data TEXT, status INT)"
            )
            connection.commit()
        finally:
            connection.close()

        with self.assertRaises(MigrationError):
            LegacyImporter(
                source_dir=self.source,
                target_path=self.root / "engine.db",
            ).run()

    def test_merges_duplicate_user_databases_by_updated_and_later_source_wins_ties(self) -> None:
        duplicate = self.source / "user" / "00001.db"
        connection = sqlite3.connect(duplicate)
        try:
            connection.execute(
                "CREATE TABLE 'db-1-v2main-node'(ky TEXT PRIMARY KEY, updated INT, data TEXT, status INT)"
            )
            connection.executemany(
                "INSERT INTO 'db-1-v2main-node' VALUES (?, ?, ?, ?)",
                [
                    ("a", 100, json.dumps({"ky": "a", "source": "00001"}), 0),
                    ("b", 200, json.dumps({"ky": "b", "source": "00001"}), 0),
                ],
            )
            connection.commit()
        finally:
            connection.close()

        target = self.root / "engine.db"
        result = LegacyImporter(
            source_dir=self.source,
            target_path=target,
            user_database_merges={1: ("00001.db", "1.db")},
        ).run()

        self.assertEqual(result.user_records, 2)
        self.assertEqual(result.merged_record_conflicts, 1)
        connection = sqlite3.connect(target)
        try:
            rows = connection.execute(
                "SELECT record_key, value_json FROM records ORDER BY record_key"
            ).fetchall()
        finally:
            connection.close()
        self.assertEqual(json.loads(rows[0][1]).get("source"), None)
        self.assertEqual(json.loads(rows[1][1])["source"], "00001")


if __name__ == "__main__":
    unittest.main()
