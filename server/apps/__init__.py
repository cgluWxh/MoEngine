from __future__ import annotations

from server.apps.base import AppRegistry
from server.apps.notekit import app as notekit_app
from server.apps.console import app as console_app


def build_registry() -> AppRegistry:
    registry = AppRegistry()
    registry.register(notekit_app)
    registry.register(console_app)
    return registry


__all__ = ["build_registry"]
