#!/usr/bin/env python3
from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path


PROJECT_ROOT = Path(__file__).resolve().parents[1]
if str(PROJECT_ROOT) not in sys.path:
    sys.path.insert(0, str(PROJECT_ROOT))

from server.legacy import LegacyScanner
from server.migration import LegacyImporter, MigrationError


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Inspect or migrate legacy NoteKit data")
    parser.add_argument("--source", type=Path, required=True, help="Legacy data directory")
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Scan the source and print an inventory without writing anything",
    )
    parser.add_argument("--target", type=Path, help="Target engine.db path")
    parser.add_argument(
        "--prefer-user-db",
        action="append",
        default=[],
        metavar="USER_ID=FILENAME",
        help="Resolve duplicate legacy user database IDs explicitly",
    )
    parser.add_argument(
        "--merge-user-db",
        action="append",
        default=[],
        metavar="USER_ID=FIRST.db,SECOND.db",
        help="Merge every database for a duplicate user by updated; later names win ties",
    )
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    if args.dry_run:
        inventory = LegacyScanner(args.source).scan()
        print(json.dumps(inventory.to_dict(), ensure_ascii=False, indent=2, sort_keys=True))
        return 0
    if args.target is None:
        print("--target is required unless --dry-run is used", file=sys.stderr)
        return 2
    try:
        choices = _parse_choices(args.prefer_user_db)
        merges = _parse_merges(args.merge_user_db)
        result = LegacyImporter(
            source_dir=args.source,
            target_path=args.target,
            user_database_choices=choices,
            user_database_merges=merges,
        ).run()
    except (MigrationError, ValueError) as exc:
        print(f"Migration failed: {exc}", file=sys.stderr)
        return 1
    print(json.dumps(result.to_dict(), ensure_ascii=False, indent=2, sort_keys=True))
    return 0


def _parse_choices(values: list[str]) -> dict[int, str]:
    choices: dict[int, str] = {}
    for value in values:
        user_id, separator, filename = value.partition("=")
        if not separator or not filename:
            raise ValueError(f"Invalid --prefer-user-db value: {value}")
        choices[int(user_id)] = filename
    return choices


def _parse_merges(values: list[str]) -> dict[int, tuple[str, ...]]:
    merges: dict[int, tuple[str, ...]] = {}
    for value in values:
        user_id, separator, filenames = value.partition("=")
        selected = tuple(name for name in filenames.split(",") if name)
        if not separator or len(selected) < 2:
            raise ValueError(f"Invalid --merge-user-db value: {value}")
        if len(selected) != len(set(selected)):
            raise ValueError(f"Duplicate filename in --merge-user-db value: {value}")
        merges[int(user_id)] = selected
    return merges


if __name__ == "__main__":
    raise SystemExit(main())
