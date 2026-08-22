from __future__ import annotations

from server.app_base import AppConfig, Application


app = Application(
    AppConfig(
        id="moengine-console",
        display_name="MoEngine",
        origins=("http://localhost:4532", "https://engine.831.moe"),
        callback_urls=(
            "http://localhost:4532/console/",
            "https://engine.831.moe/console/",
        ),
    )
)
