from __future__ import annotations

import logging
import threading
import time
from typing import Any, Mapping

from server.config import EngineConfig
from server.jobs import JobStore
from server.notifications import NotificationService
from server.ilink import ILinkRuntime
from server.telegram import TelegramRuntime


class EngineRuntime:
    def __init__(
        self,
        config: EngineConfig,
        jobs: JobStore,
        notifications: NotificationService,
        services: Mapping[str, Any],
        ilink: ILinkRuntime | None = None,
        telegram: TelegramRuntime | None = None,
    ) -> None:
        self.config = config
        self.jobs = jobs
        self.notifications = notifications
        self.services = services
        self.ilink = ilink
        self.telegram = telegram
        self._stop = threading.Event()
        self._threads: list[threading.Thread] = []
        self._next_file_cleanup_at = 0.0

    def start(self) -> None:
        if self._threads:
            return
        if self.ilink is not None:
            self.ilink.start()
        if self.telegram is not None:
            self.telegram.start()
        self._threads.append(self._start_thread("moengine-scheduler", self._scheduler_loop))
        for index in range(self.config.delivery_worker_count):
            self._threads.append(
                self._start_thread(f"moengine-delivery-{index + 1}", self._delivery_loop)
            )

    def stop(self, timeout: float = 5.0) -> None:
        self._stop.set()
        if self.ilink is not None:
            self.ilink.stop(timeout=timeout)
        if self.telegram is not None:
            self.telegram.stop(timeout=timeout)
        for thread in self._threads:
            thread.join(timeout=timeout)
        self._threads.clear()

    def _start_thread(self, name: str, target: Any) -> threading.Thread:
        thread = threading.Thread(name=name, target=target, daemon=True)
        thread.start()
        return thread

    def _scheduler_loop(self) -> None:
        while not self._stop.is_set():
            self._run_file_cleanup_if_due()
            job = self.jobs.claim_due()
            if job is None:
                self._stop.wait(self.config.scheduler_poll_seconds)
                continue
            try:
                result = self.jobs.execute(job, self.services)
                self.jobs.finish(job, result=result)
            except Exception as exc:
                logging.exception("MoEngine job failed: %s", job["id"])
                self.jobs.finish(job, error=str(exc))

    def _run_file_cleanup_if_due(self) -> None:
        now = time.monotonic()
        if now < self._next_file_cleanup_at:
            return
        self._next_file_cleanup_at = now + 86400
        try:
            self.services["files"].purge_expired_tombstones(
                ttl_days=self.config.tombstone_ttl_days
            )
        except Exception:
            logging.exception("MoEngine file tombstone cleanup failed")
        try:
            self.notifications.purge_expired_inbound_receipts(ttl_days=3)
            self.notifications.purge_expired_notifications(ttl_days=14)
        except Exception:
            logging.exception("MoEngine notification history cleanup failed")
        try:
            self.services["auth"].purge_expired_account_auth_codes()
        except Exception:
            logging.exception("MoEngine account auth code cleanup failed")

    def _delivery_loop(self) -> None:
        while not self._stop.is_set():
            delivery = self.notifications.claim_delivery()
            if delivery is None:
                self._stop.wait(self.config.scheduler_poll_seconds)
                continue
            self.notifications.deliver_claimed(delivery)
