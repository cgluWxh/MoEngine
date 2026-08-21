from __future__ import annotations

from server.apps.base import AppConfig, Application, CollectionConfig


app = Application(
    AppConfig(
        id="notekit",
        origins=(
            "http://localhost:3000",
            "http://localhost:5173",
            "http://localhost:11814",
        ),
        callback_urls=(
            "http://localhost:3000/v2/bootstrap.html",
        ),
        client_config={
            "vapid_public_key": "BNMXmHCwD4RJx89Xa_wyBID3FC5TMfU-pAurda5s33K0oOTq2WFE2ckXQm2S_yqfiYQH35VszF29t917_Ej4fwI",
        },
        collections=(
            CollectionConfig(name="node", tombstone_ttl_days=30),
            CollectionConfig(name="prefer", tombstone_ttl_days=30),
            CollectionConfig(name="file", tombstone_ttl_days=30),
        ),
    )
)
