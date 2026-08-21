from __future__ import annotations

from server.apps.base import AppConfig, Application


app = Application(
    AppConfig(
        id="moengine-console",
        display_name="MoEngine",
        origins=("http://localhost:4532",),
        callback_urls=("http://localhost:4532/console/",),
    )
)
