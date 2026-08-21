from __future__ import annotations

import json
import sqlite3
from contextlib import contextmanager
from dataclasses import asdict, dataclass, field
from pathlib import Path
from typing import Any, Iterator


@dataclass(slots=True)
class LegacyInventory:
    users: int = 0
    user_databases: int = 0
    user_tables: int = 0
    user_records: int = 0
    status_minus_one: int = 0
    status_minus_two: int = 0
    invalid_json: int = 0
    share_tables: int = 0
    share_records: int = 0
    share_metadata: int = 0
    reminder_records: int = 0
    physical_files: int = 0
    physical_file_bytes: int = 0
    file_metadata_records: int = 0
    missing_file_paths: int = 0
    duplicate_file_paths: int = 0
    duplicate_user_database_ids: dict[str, list[str]] = field(default_factory=dict)
    warnings: list[str] = field(default_factory=list)

    def to_dict(self) -> dict[str, Any]:
        return asdict(self)


class LegacyScanner:
    def __init__(self, data_dir: str | Path) -> None:
        self.data_dir = Path(data_dir).resolve()

    def scan(self) -> LegacyInventory:
        inventory = LegacyInventory()
        inventory.users = self._count_rows(self.data_dir / "users.db", "users")

        referenced_paths: list[str] = []
        user_dir = self.data_dir / "user"
        database_paths = sorted(user_dir.glob("*.db"))
        id_groups: dict[int, list[Path]] = {}
        for database_path in database_paths:
            try:
                id_groups.setdefault(int(database_path.stem), []).append(database_path)
            except ValueError:
                inventory.warnings.append(f"Invalid user database filename: {database_path.name}")
        for user_id, paths in id_groups.items():
            if len(paths) > 1:
                inventory.duplicate_user_database_ids[str(user_id)] = [path.name for path in paths]
                inventory.warnings.append(
                    f"Multiple databases map to user {user_id}: "
                    + ", ".join(path.name for path in paths)
                )

        for database_path in database_paths:
            inventory.user_databases += 1
            with self._read_only(database_path) as connection:
                tables = self._tables(connection)
                inventory.user_tables += len(tables)
                for table in tables:
                    quoted = self._quote_identifier(table)
                    row = connection.execute(
                        f"""
                        SELECT count(*) AS total,
                               coalesce(sum(status = -1), 0) AS minus_one,
                               coalesce(sum(status = -2), 0) AS minus_two,
                               coalesce(sum(json_valid(data) = 0), 0) AS invalid
                        FROM {quoted}
                        """
                    ).fetchone()
                    inventory.user_records += row["total"]
                    inventory.status_minus_one += row["minus_one"]
                    inventory.status_minus_two += row["minus_two"]
                    inventory.invalid_json += row["invalid"]
                    if table.endswith("-file"):
                        for data_row in connection.execute(f"SELECT data FROM {quoted}"):
                            try:
                                value = json.loads(data_row["data"])
                            except (TypeError, json.JSONDecodeError):
                                continue
                            path = value.get("fileInfo", {}).get("path")
                            if isinstance(path, str) and path:
                                referenced_paths.append(path)

        self._scan_shares(inventory)
        inventory.reminder_records = self._count_rows(self.data_dir / "tasks.db", "reminder")
        inventory.file_metadata_records = len(referenced_paths)

        seen_paths: set[str] = set()
        for legacy_path in referenced_paths:
            if legacy_path in seen_paths:
                inventory.duplicate_file_paths += 1
            seen_paths.add(legacy_path)
            if not self.resolve_legacy_path(legacy_path).is_file():
                inventory.missing_file_paths += 1

        for root_name in ("files", "images"):
            root = self.data_dir / root_name
            for path in root.rglob("*") if root.exists() else ():
                if path.is_file():
                    inventory.physical_files += 1
                    inventory.physical_file_bytes += path.stat().st_size

        return inventory

    def iter_file_records(self) -> Iterator[tuple[int, dict[str, Any]]]:
        user_dir = self.data_dir / "user"
        for database_path in sorted(user_dir.glob("*.db")):
            try:
                user_id = int(database_path.stem)
            except ValueError:
                continue
            with self._read_only(database_path) as connection:
                for table in self._tables(connection):
                    if not table.endswith("-file"):
                        continue
                    quoted = self._quote_identifier(table)
                    for row in connection.execute(f"SELECT data FROM {quoted}"):
                        try:
                            value = json.loads(row["data"])
                        except (TypeError, json.JSONDecodeError):
                            continue
                        if isinstance(value, dict):
                            yield user_id, value

    def resolve_legacy_path(self, legacy_path: str) -> Path:
        path = Path(legacy_path)
        if path.is_absolute():
            return path
        if path.parts and path.parts[0] == self.data_dir.name:
            return self.data_dir.parent / path
        return self.data_dir / path

    def _scan_shares(self, inventory: LegacyInventory) -> None:
        path = self.data_dir / "share.db"
        if not path.exists():
            return
        with self._read_only(path) as connection:
            all_tables = self._tables(connection)
            share_tables = [name for name in all_tables if name.startswith("share_")]
            inventory.share_tables = len(share_tables)
            inventory.share_metadata = self._count_rows_from_connection(
                connection, "shares_metadata"
            )
            metadata_ids = {
                row["share_id"]
                for row in connection.execute("SELECT share_id FROM shares_metadata")
            }
            for table in share_tables:
                count = self._count_rows_from_connection(connection, table)
                inventory.share_records += count
                share_id = table.removeprefix("share_")
                if share_id not in metadata_ids:
                    inventory.warnings.append(
                        f"Share table without metadata: {share_id} ({count} records)"
                    )

    @staticmethod
    @contextmanager
    def _read_only(path: Path) -> Iterator[sqlite3.Connection]:
        if not path.exists():
            raise FileNotFoundError(path)
        connection = sqlite3.connect(f"file:{path}?mode=ro", uri=True)
        connection.row_factory = sqlite3.Row
        try:
            yield connection
        finally:
            connection.close()

    def _count_rows(self, path: Path, table: str) -> int:
        if not path.exists():
            return 0
        with self._read_only(path) as connection:
            return self._count_rows_from_connection(connection, table)

    @classmethod
    def _count_rows_from_connection(cls, connection: sqlite3.Connection, table: str) -> int:
        exists = connection.execute(
            "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?",
            (table,),
        ).fetchone()
        if exists is None:
            return 0
        return int(
            connection.execute(
                f"SELECT count(*) FROM {cls._quote_identifier(table)}"
            ).fetchone()[0]
        )

    @staticmethod
    def _tables(connection: sqlite3.Connection) -> list[str]:
        return [
            row["name"]
            for row in connection.execute(
                """
                SELECT name FROM sqlite_master
                WHERE type = 'table' AND name NOT LIKE 'sqlite_%'
                ORDER BY name
                """
            )
        ]

    @staticmethod
    def _quote_identifier(value: str) -> str:
        return '"' + value.replace('"', '""') + '"'
