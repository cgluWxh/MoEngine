from __future__ import annotations

import tempfile
import unittest
from pathlib import Path

from server.app import create_app
from server.app_base import AppConfig, Application, RealtimeConfig
from server.config import EngineConfig
from server.realtime import NAMESPACE


class RealtimeTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        config = EngineConfig.for_data_dir(Path(self.temporary.name))
        self.flask_app = create_app(config)
        self.registry = self.flask_app.extensions["app_registry"]
        self.hub = self.flask_app.extensions["realtime_hub"]
        self.application = Application(AppConfig(
            id="realtime-test",
            display_name="Realtime Test",
            origins=("https://client.example",),
            realtime=RealtimeConfig(enabled=True),
        ))
        self.registry.register(self.application)

    def test_event_handlers_use_synchronous_dispatch(self) -> None:
        self.assertFalse(self.hub.socketio.server.async_handlers)

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def connect(self, room_id: str = "room-1"):
        return self.hub.socketio.test_client(
            self.flask_app,
            namespace=NAMESPACE,
            auth={
                "appId": self.application.id,
                "roomId": room_id,
                "protocolVersion": 1,
            },
            headers={"Origin": "https://client.example"},
        )

    def test_clients_broadcast_only_within_app_room(self) -> None:
        sender = self.connect()
        receiver = self.connect()
        other_room = self.connect("room-2")
        sender.get_received(NAMESPACE)
        receiver.get_received(NAMESPACE)
        other_room.get_received(NAMESPACE)

        sender.emit("message", {"text": "hello"}, namespace=NAMESPACE)

        self.assertEqual(sender.get_received(NAMESPACE), [])
        self.assertEqual(
            receiver.get_received(NAMESPACE),
            [{"name": "message", "args": {"text": "hello"}, "namespace": NAMESPACE}],
        )
        self.assertEqual(other_room.get_received(NAMESPACE), [])

    def test_python_handler_and_server_room_emit(self) -> None:
        @self.application.realtime("question")
        def question(context, payload):
            context.room.emit("answer", {"value": payload["value"] + 1})

        first = self.connect()
        second = self.connect()
        first.get_received(NAMESPACE)
        second.get_received(NAMESPACE)

        first.emit("question", {"value": 4}, namespace=NAMESPACE)

        for client in (first, second):
            self.assertEqual(client.get_received(NAMESPACE)[0]["name"], "answer")
        self.hub.for_app(self.application.id).room("room-1").emit("server", {"ok": True})
        for client in (first, second):
            self.assertEqual(client.get_received(NAMESPACE)[0]["name"], "server")

    def test_disconnect_app_can_target_loaded_at_generation(self) -> None:
        client = self.connect()
        client.get_received(NAMESPACE)
        generation = self.registry.loaded_at(self.application.id)

        self.assertEqual(
            self.hub.disconnect_app(
                self.application.id, generation=generation, reason="app_reload"
            ),
            1,
        )
        self.assertFalse(client.is_connected(NAMESPACE))

    def test_rejects_wrong_origin_and_disabled_application(self) -> None:
        wrong_origin = self.hub.socketio.test_client(
            self.flask_app,
            namespace=NAMESPACE,
            auth={"appId": self.application.id, "roomId": "room-1", "protocolVersion": 1},
            headers={"Origin": "https://attacker.example"},
        )
        self.assertFalse(wrong_origin.is_connected(NAMESPACE))

        disabled = Application(AppConfig(id="disabled", display_name="Disabled"))
        self.registry.register(disabled)
        disabled_client = self.hub.socketio.test_client(
            self.flask_app,
            namespace=NAMESPACE,
            auth={"appId": "disabled", "roomId": "room-1", "protocolVersion": 1},
        )
        self.assertFalse(disabled_client.is_connected(NAMESPACE))


if __name__ == "__main__":
    unittest.main()
