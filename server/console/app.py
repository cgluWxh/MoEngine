from server.app_base import AppConfig, Application, RealtimeConfig


app = Application(
    AppConfig(
        id="moengine-console",
        display_name="MoEngine",
        origins=("http://app.localhost:4532", "https://app.831.moe"),
        callback_urls=(
            "http://app.localhost:4532/console/",
            "https://app.831.moe/console/",
        ),
        realtime=RealtimeConfig(enabled=True, client_broadcast=False),
    )
)
