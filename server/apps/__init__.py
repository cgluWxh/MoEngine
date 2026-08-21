from __future__ import annotations

from server.apps.base import AppRegistry
from server.apps.notekit import app as notekit_app


def build_registry() -> AppRegistry:
    registry = AppRegistry()
    registry.register(notekit_app)
    return registry


__all__ = ["build_registry"]

