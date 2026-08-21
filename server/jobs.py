from __future__ import annotations

import json
import secrets
import time
from dataclasses import dataclass
from datetime import datetime, timezone
from typing import Any, Mapping

from croniter import croniter

from server.apps.base import AppRegistry, JobContext
from server.db import Database


class JobError(ValueError):
    pass


class JobNotFound(JobError):
    pass


@dataclass(frozen=True, slots=True)
class JobExecutionResult:
    result: Any = None
    reschedule_at: int | None = None


@dataclass(frozen=True, slots=True)
class JobSchedule:
    type: str
    value: Mapping[str, Any]


class JobStore:
    def __init__(self, database: Database, registry: AppRegistry) -> None:
        self.database = database
        self.registry = registry

    def create(
        self,
        *,
        app_id: str,
        owner_user_id: int,
        handler_name: str,
        schedule_type: str,
        schedule: Mapping[str, Any],
        payload: Mapping[str, Any],
        enabled: bool = True,
    ) -> dict[str, Any]:
        self._validate_handler(app_id, handler_name)
        now = int(time.time())
        next_run = self.next_run(schedule_type, schedule, now=now - 1) if enabled else None
        job_id = f"mj_{secrets.token_urlsafe(18)}"
        with self.database.transaction() as connection:
            connection.execute(
                """
                INSERT INTO jobs(id, app_id, handler_name, owner_user_id, schedule_type,
                    schedule_json, payload_json, next_run_at, enabled, running_since,
                    last_run_at, last_result_json, created_at, updated_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL, ?, ?)
                """,
                (
                    job_id, app_id, handler_name, owner_user_id, schedule_type,
                    self._json(schedule), self._json(payload), next_run, int(enabled), now, now,
                ),
            )
        return self.get(app_id=app_id, owner_user_id=owner_user_id, job_id=job_id)

    def list(self, *, app_id: str, owner_user_id: int) -> list[dict[str, Any]]:
        with self.database.reading() as connection:
            rows = connection.execute(
                "SELECT * FROM jobs WHERE app_id=? AND owner_user_id=? ORDER BY created_at DESC",
                (app_id, owner_user_id),
            ).fetchall()
        return [self._serialize(row) for row in rows]

    def upsert_managed(
        self,
        *,
        connection: Any,
        app_id: str,
        owner_user_id: int,
        handler_name: str,
        source_key: str,
        source_slot: str,
        run_at: int,
        payload: Mapping[str, Any],
    ) -> str:
        self._validate_handler(app_id, handler_name)
        if run_at <= 0:
            raise JobError("managed job requires a positive run_at")
        now = int(time.time())
        job_id = f"mj_{secrets.token_urlsafe(18)}"
        connection.execute(
            """
            INSERT INTO jobs(id, app_id, handler_name, owner_user_id, schedule_type,
                schedule_json, payload_json, next_run_at, enabled, running_since,
                last_run_at, last_result_json, source_key, source_slot, created_at, updated_at)
            VALUES (?, ?, ?, ?, 'once', ?, ?, ?, 1, NULL, NULL, NULL, ?, ?, ?, ?)
            ON CONFLICT(app_id, owner_user_id, source_key, source_slot)
            WHERE source_key IS NOT NULL AND source_slot IS NOT NULL
            DO UPDATE SET
                handler_name=excluded.handler_name,
                schedule_type='once',
                schedule_json=excluded.schedule_json,
                payload_json=excluded.payload_json,
                next_run_at=excluded.next_run_at,
                enabled=1,
                running_since=NULL,
                updated_at=excluded.updated_at
            """,
            (
                job_id, app_id, handler_name, owner_user_id,
                self._json({"run_at": run_at}), self._json(payload), run_at,
                source_key, source_slot, now, now,
            ),
        )
        row = connection.execute(
            """
            SELECT id FROM jobs
            WHERE app_id=? AND owner_user_id=? AND source_key=? AND source_slot=?
            """,
            (app_id, owner_user_id, source_key, source_slot),
        ).fetchone()
        assert row is not None
        return str(row["id"])

    def delete_managed_except(
        self,
        *,
        connection: Any,
        app_id: str,
        owner_user_id: int,
        source_key: str,
        keep_slots: set[str],
    ) -> int:
        if keep_slots:
            placeholders = ",".join("?" for _ in keep_slots)
            cursor = connection.execute(
                f"""
                DELETE FROM jobs
                WHERE app_id=? AND owner_user_id=? AND source_key=?
                  AND source_slot NOT IN ({placeholders})
                """,
                (app_id, owner_user_id, source_key, *sorted(keep_slots)),
            )
        else:
            cursor = connection.execute(
                "DELETE FROM jobs WHERE app_id=? AND owner_user_id=? AND source_key=?",
                (app_id, owner_user_id, source_key),
            )
        return int(cursor.rowcount)

    def get(self, *, app_id: str, owner_user_id: int, job_id: str) -> dict[str, Any]:
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT * FROM jobs WHERE id=? AND app_id=? AND owner_user_id=?",
                (job_id, app_id, owner_user_id),
            ).fetchone()
        if row is None:
            raise JobNotFound(job_id)
        return self._serialize(row)

    def update(
        self,
        *,
        app_id: str,
        owner_user_id: int,
        job_id: str,
        schedule_type: str | None = None,
        schedule: Mapping[str, Any] | None = None,
        payload: Mapping[str, Any] | None = None,
        enabled: bool | None = None,
    ) -> dict[str, Any]:
        current = self.get(app_id=app_id, owner_user_id=owner_user_id, job_id=job_id)
        next_type = schedule_type or current["schedule_type"]
        next_schedule = schedule or current["schedule"]
        next_payload = payload or current["payload"]
        next_enabled = current["enabled"] if enabled is None else enabled
        next_run = self.next_run(next_type, next_schedule, now=int(time.time()) - 1) if next_enabled else None
        with self.database.transaction() as connection:
            connection.execute(
                """
                UPDATE jobs SET schedule_type=?, schedule_json=?, payload_json=?, next_run_at=?,
                    enabled=?, running_since=NULL, updated_at=? WHERE id=? AND app_id=? AND owner_user_id=?
                """,
                (
                    next_type, self._json(next_schedule), self._json(next_payload), next_run,
                    int(next_enabled), int(time.time()), job_id, app_id, owner_user_id,
                ),
            )
        return self.get(app_id=app_id, owner_user_id=owner_user_id, job_id=job_id)

    def delete(self, *, app_id: str, owner_user_id: int, job_id: str) -> None:
        with self.database.transaction() as connection:
            cursor = connection.execute(
                "DELETE FROM jobs WHERE id=? AND app_id=? AND owner_user_id=?",
                (job_id, app_id, owner_user_id),
            )
            if cursor.rowcount != 1:
                raise JobNotFound(job_id)

    def claim_due(self, *, now: int | None = None) -> dict[str, Any] | None:
        current = int(time.time()) if now is None else now
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                """
                SELECT * FROM jobs WHERE enabled=1 AND next_run_at IS NOT NULL AND next_run_at <= ?
                  AND (running_since IS NULL OR running_since < ?)
                ORDER BY next_run_at, id LIMIT 1
                """,
                (current, current - 600),
            ).fetchone()
            if row is None:
                return None
            claimed = connection.execute(
                "UPDATE jobs SET running_since=?, updated_at=? WHERE id=? AND (running_since IS NULL OR running_since < ?)",
                (current, current, row["id"], current - 600),
            )
            if claimed.rowcount != 1:
                return None
        claimed_row = dict(row)
        claimed_row["running_since"] = current
        claimed_row["updated_at"] = current
        return self._serialize(claimed_row)

    def finish(self, job: Mapping[str, Any], *, result: Any = None, error: str | None = None) -> None:
        now = int(time.time())
        schedule_type = str(job["schedule_type"])
        public_result = result
        if error is not None and job.get("source_key"):
            enabled = True
            next_run = now + 60
        elif isinstance(result, JobExecutionResult):
            public_result = result.result
            next_run = result.reschedule_at
            enabled = next_run is not None
        else:
            enabled = schedule_type != "once"
            next_run = self.next_run(schedule_type, job["schedule"], now=now) if enabled else None
        outcome = {"ok": error is None, "result": public_result if error is None else None, "error": error}
        with self.database.transaction() as connection:
            if next_run is None:
                connection.execute(
                    "DELETE FROM jobs WHERE id=? AND running_since=?",
                    (job["id"], job.get("running_since")),
                )
                return
            connection.execute(
                """
                UPDATE jobs SET enabled=?, next_run_at=?, running_since=NULL, last_run_at=?,
                    schedule_json=?, last_result_json=?, updated_at=?
                WHERE id=? AND running_since=?
                """,
                (
                    int(enabled), next_run, now,
                    self._json({"run_at": next_run}) if next_run is not None and schedule_type == "once" else self._json(job["schedule"]),
                    self._json(outcome), now, job["id"], job.get("running_since"),
                ),
            )

    def execute(self, job: Mapping[str, Any], services: Mapping[str, Any]) -> Any:
        if job["handler_name"] == "notification.send":
            payload = job["payload"]
            return services["notifications"].send(
                user_id=int(job["owner_user_id"]), app_id=str(job["app_id"]),
                title=str(payload.get("title", "")), body=str(payload.get("body", "")),
                data=payload.get("data") if isinstance(payload.get("data"), dict) else {},
            )
        application = self.registry.get(str(job["app_id"]))
        handler = application.jobs[str(job["handler_name"])]
        return handler(
            JobContext(
                app_id=application.id, user_id=int(job["owner_user_id"]), services=services,
            ),
            dict(job["payload"]),
        )

    def _validate_handler(self, app_id: str, handler_name: str) -> None:
        application = self.registry.get(app_id)
        if handler_name != "notification.send" and handler_name not in application.jobs:
            raise JobError(f"Unknown job handler: {app_id}.{handler_name}")

    @staticmethod
    def next_run(schedule_type: str, schedule: Mapping[str, Any], *, now: int) -> int:
        if schedule_type == "once":
            run_at = int(schedule.get("run_at", 0))
            if run_at <= 0:
                raise JobError("once schedule requires a positive run_at")
            return run_at
        if schedule_type == "interval":
            seconds = int(schedule.get("seconds", 0))
            if seconds < 1:
                raise JobError("interval seconds must be positive")
            start_at = int(schedule.get("start_at", now + seconds))
            if start_at > now:
                return start_at
            elapsed = now - start_at
            return start_at + (elapsed // seconds + 1) * seconds
        if schedule_type == "cron":
            expression = str(schedule.get("expression", ""))
            if not croniter.is_valid(expression):
                raise JobError("invalid cron expression")
            timezone_name = str(schedule.get("timezone", "UTC"))
            try:
                from zoneinfo import ZoneInfo
                zone = ZoneInfo(timezone_name)
            except Exception as exc:
                raise JobError("invalid cron timezone") from exc
            base = datetime.fromtimestamp(now, tz=zone)
            return int(croniter(expression, base).get_next(datetime).timestamp())
        raise JobError("schedule_type must be once, interval, or cron")

    @staticmethod
    def _json(value: Any) -> str:
        try:
            return json.dumps(value, ensure_ascii=False, separators=(",", ":"), default=str)
        except (TypeError, ValueError) as exc:
            raise JobError("value must be JSON serializable") from exc

    @staticmethod
    def _serialize(row: Any) -> dict[str, Any]:
        return {
            "id": row["id"], "app_id": row["app_id"], "handler_name": row["handler_name"],
            "owner_user_id": row["owner_user_id"], "schedule_type": row["schedule_type"],
            "schedule": json.loads(row["schedule_json"]), "payload": json.loads(row["payload_json"]),
            "next_run_at": row["next_run_at"], "enabled": bool(row["enabled"]),
            "running_since": row["running_since"], "last_run_at": row["last_run_at"],
            "last_result": json.loads(row["last_result_json"]) if row["last_result_json"] else None,
            "created_at": row["created_at"], "updated_at": row["updated_at"],
            "source_key": row["source_key"], "source_slot": row["source_slot"],
        }
