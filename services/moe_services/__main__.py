"""由 moe-core 启动：python -m moe_services。

环境变量（core 注入）：
    PORT                 监听 127.0.0.1:PORT
    DATA_DIR             services.sqlite 所在目录
    MOE_CONFIG           平台 config.json（VAPID、企业微信、公众号 token 等渠道密钥）
    MOE_SERVICES_TOKEN   core 转发请求时带的 token
    MOE_INTERNAL_URL / MOE_INTERNAL_TOKEN   调 core 内部接口（App 列表、inbound 转发）
    MOE_CHANNEL_POLLING  为 0 时不轮询 iLink / Telegram（本地调试时避免抢走线上机器人的消息）
"""
from __future__ import annotations

import json
import logging
import os
import signal
import threading
from pathlib import Path

from werkzeug.serving import make_server

from moe_services.core import Apps
from moe_services.db import Database
from moe_services.ilink import ILinkRuntime
from moe_services.notifications import ChannelRegistry, NotificationService
from moe_services.telegram import DEFAULT_TELEGRAM_API_BASE, TelegramRuntime
from moe_services.web import create_app

DELIVERY_WORKERS = 2
POLL_SECONDS = 1.0
CLEANUP_SECONDS = 3600.0


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(name)s: %(message)s")
    port = int(os.environ["PORT"])
    data_dir = Path(os.environ["DATA_DIR"])
    config_path = os.environ.get("MOE_CONFIG", "")
    channel_config = json.loads(Path(config_path).read_text(encoding="utf-8")) if config_path else {}
    polling = os.environ.get("MOE_CHANNEL_POLLING", "1") != "0"

    database = Database(data_dir / "services.sqlite")
    database.initialize()
    apps = Apps(os.environ["MOE_INTERNAL_URL"], os.environ["MOE_INTERNAL_TOKEN"])
    channels = ChannelRegistry(channel_config)
    notifications = NotificationService(database, channels, apps)
    ilink = ILinkRuntime(database, notifications, channels.ilink())
    telegram = TelegramRuntime(
        database, notifications, channels.telegram(),
        api_base=str(channel_config.get("telegram_api_base", DEFAULT_TELEGRAM_API_BASE)),
    )
    stop = threading.Event()

    def deliver() -> None:
        while not stop.is_set():
            try:
                delivery = notifications.claim_delivery()
            except Exception:
                logging.exception("claim delivery failed")
                delivery = None
            if delivery is None:
                stop.wait(POLL_SECONDS)
                continue
            notifications.deliver_claimed(delivery)

    def cleanup() -> None:
        while not stop.wait(CLEANUP_SECONDS):
            try:
                notifications.purge_expired_inbound_receipts(ttl_days=3)
                notifications.purge_expired_notifications(ttl_days=14)
            except Exception:
                logging.exception("notification history cleanup failed")

    threads = [threading.Thread(name=f"delivery-{i + 1}", target=deliver, daemon=True) for i in range(DELIVERY_WORKERS)]
    threads.append(threading.Thread(name="cleanup", target=cleanup, daemon=True))
    for thread in threads:
        thread.start()
    def declare_routes() -> None:
        # 给已有的 inbound 渠道补上 moe.yaml 声明的路由。core 的内部接口可能还没起来，重试几次。
        for attempt in range(10):
            try:
                notifications.ensure_declared_inbound_routes()
                return
            except Exception as exc:
                if attempt == 9:
                    logging.exception("could not create declared inbound routes")
                elif stop.wait(2):
                    return
                else:
                    logging.info("declared inbound routes not ready yet: %s", exc)

    threading.Thread(name="declare-routes", target=declare_routes, daemon=True).start()
    if polling:
        ilink.start()
        telegram.start()
    else:
        # 发送仍然需要绑定 sender；不启动轮询线程。
        channels.ilink().bind_sender(ilink.send)
        channels.telegram().bind_sender(telegram.send)
        logging.warning("MOE_CHANNEL_POLLING=0: iLink and Telegram are not polled")

    app = create_app(
        database=database, notifications=notifications, channels=channels, ilink=ilink,
        telegram=telegram, channel_config=channel_config,
        services_token=os.environ["MOE_SERVICES_TOKEN"],
    )
    server = make_server("127.0.0.1", port, app, threaded=True)

    def shutdown(*_: object) -> None:
        stop.set()
        threading.Thread(target=server.shutdown, daemon=True).start()

    signal.signal(signal.SIGTERM, shutdown)
    signal.signal(signal.SIGINT, shutdown)
    logging.info("moe-services listening on 127.0.0.1:%d (channel polling %s)", port, "on" if polling else "off")
    try:
        server.serve_forever()
    finally:
        stop.set()
        ilink.stop(timeout=2)
        telegram.stop(timeout=2)


if __name__ == "__main__":
    main()
