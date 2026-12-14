"""把旧引擎 engine.db 里的通知数据导入 services.sqlite（只能导入到空库）。

    python -m moe_services.migrate <engine.db> <services.sqlite>

导入：渠道 endpoint、通知偏好、快速通知 URL、inbound 路由、14 天内的通知和投递记录。
旧路由的 handler 名换成新 App 在 moe.yaml 里声明的 inbound path（见 HANDLER_PATHS）；
没有对应关系的路由不导入。旧库中未完成的投递标成 skipped，不会在新系统里补发。
"""
from __future__ import annotations

import sqlite3
import sys
import time
from pathlib import Path

from moe_services.db import Database

# (App, 旧 handler 名) → 新 inbound path。App 迁移时在 moe.yaml 里声明同样的 path。
HANDLER_PATHS: dict[tuple[str, str], str] = {
    ("notekit", "rpost"): "/api/inbound/rpost",
    ("notekit", "rpost_ai"): "/api/inbound/rpost-ai",
}

COPIED = [
    "notification_endpoints",
    "notification_endpoint_preferences",
    "notification_quick_endpoints",
]
HISTORY_DAYS = 14


def migrate(engine_path: str, target_path: str) -> dict[str, int]:
    target = Database(target_path)
    target.initialize()
    source = sqlite3.connect(f"file:{Path(engine_path).resolve()}?mode=ro", uri=True)
    source.row_factory = sqlite3.Row
    counts: dict[str, int] = {}
    with target.transaction(immediate=True) as out:
        if out.execute("SELECT count(*) FROM notification_endpoints").fetchone()[0]:
            raise SystemExit("services.sqlite already has endpoints; refusing to migrate twice")

        def copy(table: str, rows: list[sqlite3.Row]) -> None:
            columns = [c[1] for c in out.execute(f"PRAGMA table_info({table})")]
            for row in rows:
                values = [row[c] for c in columns]
                out.execute(
                    f"INSERT INTO {table}({','.join(columns)}) VALUES ({','.join('?' * len(columns))})",
                    values,
                )
            counts[table] = len(rows)

        for table in COPIED:
            copy(table, source.execute(f"SELECT * FROM {table}").fetchall())

        routes = []
        dropped = 0
        for row in source.execute("SELECT * FROM inbound_routes").fetchall():
            path = HANDLER_PATHS.get((row["target_app_id"], row["handler_name"]))
            if path is None:
                dropped += 1
                continue
            item = dict(row)
            item["handler_name"] = path
            routes.append(item)
        copy("inbound_routes", routes)  # type: ignore[arg-type]
        counts["inbound_routes_dropped"] = dropped

        since = int(time.time()) - HISTORY_DAYS * 86400
        copy("notifications", source.execute(
            "SELECT * FROM notifications WHERE created_at >= ?", (since,)
        ).fetchall())
        copy("notification_deliveries", source.execute(
            """
            SELECT d.* FROM notification_deliveries d JOIN notifications n ON n.id = d.notification_id
            WHERE n.created_at >= ?
            """,
            (since,),
        ).fetchall())
        counts["deliveries_skipped"] = out.execute(
            """
            UPDATE notification_deliveries SET status='skipped', locked_at=NULL, next_attempt_at=NULL,
                last_error=COALESCE(last_error, 'not delivered before migration')
            WHERE status IN ('pending', 'sending', 'retrying')
            """
        ).rowcount
    source.close()
    return counts


def main() -> None:
    if len(sys.argv) != 3:
        raise SystemExit(__doc__)
    for name, count in migrate(sys.argv[1], sys.argv[2]).items():
        print(f"{name}: {count}")


if __name__ == "__main__":
    main()
