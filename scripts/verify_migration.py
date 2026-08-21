#!/usr/bin/env python3
from __future__ import annotations

import argparse
import json
import sqlite3
import sys
from pathlib import Path


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Verify a migrated New Engine database")
    parser.add_argument("--source", type=Path, required=True, help="Legacy data directory")
    parser.add_argument("--target", type=Path, required=True, help="Migrated engine.db")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    source = args.source.resolve()
    target = args.target.resolve()
    if not target.is_file():
        print(f"Target does not exist: {target}", file=sys.stderr)
        return 2

    connection = sqlite3.connect(f"file:{target}?mode=ro", uri=True)
    connection.row_factory = sqlite3.Row
    try:
        integrity = connection.execute("PRAGMA integrity_check").fetchone()[0]
        foreign_key_errors = connection.execute("PRAGMA foreign_key_check").fetchall()
        counts = {
            table: connection.execute(f'SELECT count(*) FROM "{table}"').fetchone()[0]
            for table in ("users", "spaces", "records", "files", "jobs")
        }
        invalid_record_json = connection.execute(
            "SELECT count(*) FROM records WHERE value_json IS NOT NULL AND json_valid(value_json) = 0"
        ).fetchone()[0]
        sequence = connection.execute(
            "SELECT current_seq FROM sync_clock WHERE id = 1"
        ).fetchone()[0]
        maximum_sequence = connection.execute(
            "SELECT coalesce(max(server_seq), 0) FROM records"
        ).fetchone()[0]

        missing_files = 0
        size_mismatches = 0
        total_file_bytes = 0
        for row in connection.execute("SELECT storage_key, size_bytes FROM files"):
            path = source / row["storage_key"]
            if not path.is_file():
                missing_files += 1
                continue
            actual_size = path.stat().st_size
            total_file_bytes += actual_size
            if actual_size != row["size_bytes"]:
                size_mismatches += 1

        report = {
            "counts": counts,
            "foreign_key_errors": len(foreign_key_errors),
            "integrity": integrity,
            "invalid_record_json": invalid_record_json,
            "missing_files": missing_files,
            "sequence": sequence,
            "sequence_matches_max_record": sequence == maximum_sequence,
            "size_mismatches": size_mismatches,
            "total_file_bytes": total_file_bytes,
        }
        print(json.dumps(report, ensure_ascii=False, indent=2, sort_keys=True))
        valid = (
            integrity == "ok"
            and not foreign_key_errors
            and invalid_record_json == 0
            and missing_files == 0
            and size_mismatches == 0
            and sequence == maximum_sequence
        )
        return 0 if valid else 1
    finally:
        connection.close()


if __name__ == "__main__":
    raise SystemExit(main())

