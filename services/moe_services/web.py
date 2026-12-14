"""moe-services 的 HTTP 接口。只监听本机，所有请求都由 core 转发而来。

core 在每个请求上带 X-Moe-Services-Token（启动时生成，经环境变量交给本进程）；
用户接口另带 X-Moe-User-Id（core 已经校验过平台会话和 Origin）。

    GET  /healthz                                    core 的健康检查（不需要 token）
    POST /v1/notify                                  App 发通知（X-Moe-App-Id 由 core 设置）
    GET|POST /api/push/<token>                       快速通知 URL（公开）
    GET|POST /inbound/wechat                         微信公众号回调（公开，签名校验）
    /api/v1/notifications/...                        当前用户的通知设置（见下面的路由）
"""
from __future__ import annotations

import hashlib
import hmac
import json
import logging
import time
from typing import Any, Mapping
from xml.etree import ElementTree
from xml.sax.saxutils import escape as xml_escape

from flask import Flask, jsonify, request

from moe_services.db import Database
from moe_services.ilink import DEFAULT_ILINK_BASE_URL, ILinkRuntime, fetch_ilink_qr, poll_ilink_qr
from moe_services.notifications import (
    INBOUND_FAILED_REPLY,
    ChannelRegistry,
    NotificationError,
    NotificationNotFound,
    NotificationService,
)
from moe_services.telegram import TelegramRuntime

USER_PREFIX = "/api/v1/notifications"


def create_app(
    *,
    database: Database,
    notifications: NotificationService,
    channels: ChannelRegistry,
    ilink: ILinkRuntime,
    telegram: TelegramRuntime,
    channel_config: Mapping[str, Any],
    services_token: str,
) -> Flask:
    app = Flask(__name__)
    app.json.ensure_ascii = False  # type: ignore[attr-defined]
    ilink_base_url = str(channel_config.get("ilink_base_url", DEFAULT_ILINK_BASE_URL)).rstrip("/")

    @app.before_request
    def require_core():
        if request.path == "/healthz":
            return None
        if not services_token or not hmac.compare_digest(
            request.headers.get("X-Moe-Services-Token", ""), services_token
        ):
            return jsonify(error="forbidden", message="requests must come through moe-core"), 403
        return None

    def user_id() -> int | None:
        try:
            value = int(request.headers.get("X-Moe-User-Id", ""))
        except ValueError:
            return None
        return value if value > 0 else None

    def body() -> dict[str, Any]:
        payload = request.get_json(silent=True)
        return payload if isinstance(payload, dict) else {}

    def optional_string(value: Any) -> str | None:
        if not isinstance(value, str):
            return None
        value = value.strip()
        return value or None

    @app.errorhandler(NotificationNotFound)
    def not_found(exc: Exception):
        return jsonify(error="not_found", message=str(exc)), 404

    @app.errorhandler(NotificationError)
    def invalid(exc: Exception):
        return jsonify(error="invalid_request", message=str(exc)), 400

    @app.get("/healthz")
    def healthz():
        return jsonify(ok=True)

    # ---- App 发通知（经 core 内部接口） ----

    @app.post("/v1/notify")
    def notify():
        app_id = request.headers.get("X-Moe-App-Id", "")
        payload = body()
        try:
            target = int(payload.get("user_id"))
        except (TypeError, ValueError):
            return jsonify(error="invalid_request", message="user_id is required"), 400
        data = payload.get("data") if isinstance(payload.get("data"), dict) else {}
        for name in ("url", "tag", "icon"):
            value = payload.get(name)
            if isinstance(value, str) and value:
                data[name] = value
        item = notifications.send(
            user_id=target, app_id=app_id or "default",
            title=str(payload.get("title") or ""), body=str(payload.get("body") or ""), data=data,
        )
        return jsonify(notification=item), 201

    # ---- 公开入口 ----

    @app.route("/api/push/<token>", methods=["GET", "POST"])
    def quick_push(token: str):
        payload = body() if request.is_json else request.values.to_dict()
        title = str(payload.get("title")) if payload.get("title") is not None else None
        text = str(payload.get("body") or payload.get("msg") or "")
        app_id = str(payload.get("app_id") or "default").strip() or "default"
        data = payload.get("data") if isinstance(payload.get("data"), dict) else {}
        for name in ("url", "tag", "icon"):
            value = payload.get(name)
            if isinstance(value, str) and value:
                data[name] = value
        if len(app_id) > 120:
            return jsonify(error="invalid_request", message="app_id is too long"), 400
        item = notifications.send_quick(token=token, app_id=app_id, title=title, body=text, data=data)
        return jsonify(code=0, notification=item)

    @app.route("/inbound/wechat", methods=["GET", "POST"])
    def wechat_inbound():
        token = str(channel_config.get("wechat_token", ""))
        signature = request.args.get("signature", "")
        timestamp = request.args.get("timestamp", "")
        nonce = request.args.get("nonce", "")
        expected = hashlib.sha1("".join(sorted((token, timestamp, nonce))).encode()).hexdigest()
        if not token or not hmac.compare_digest(signature, expected):
            return "", 403
        if request.method == "GET":
            return request.args.get("echostr", "")
        try:
            root = ElementTree.fromstring(request.get_data())
            if root.findtext("MsgType") != "text":
                return "success"
            sender = root.findtext("FromUserName") or request.args.get("openid", "")
            recipient = root.findtext("ToUserName") or ""
            content = root.findtext("Content") or ""
            message_id = root.findtext("MsgId") or f"wechat-{timestamp}-{sender}"
            with database.reading() as connection:
                row = connection.execute(
                    """
                    SELECT id FROM notification_endpoints
                    WHERE channel = 'wechat' AND enabled = 1
                      AND json_extract(endpoint_json, '$.openid') = ?
                    """,
                    (sender,),
                ).fetchone()
            if row is None:
                return _wechat_text_reply(
                    sender, recipient,
                    f"未登记的微信账号 {sender}，请到 MoEngine 控制台绑定该 openid",
                )
            try:
                result = notifications.dispatch_inbound(
                    endpoint_id=str(row["id"]), channel="wechat",
                    external_message_id=message_id, text=content, sender_id=sender,
                    raw={"openid": sender, "msg_type": "text"},
                )
            except Exception:
                app.logger.exception("WeChat inbound dispatch failed")
                result = INBOUND_FAILED_REPLY
            return _wechat_text_reply(sender, recipient, str(result)) if isinstance(result, str) and result else "success"
        except Exception:
            app.logger.exception("WeChat inbound message failed")
            return "success"

    # ---- 当前用户的通知设置 ----

    def user_route(rule: str, **options):
        def decorate(view):
            def wrapped(*args, **kwargs):
                uid = user_id()
                if uid is None:
                    return jsonify(error="unauthorized"), 401
                return view(uid, *args, **kwargs)
            wrapped.__name__ = view.__name__
            return app.route(USER_PREFIX + rule, **options)(wrapped)
        return decorate

    @user_route("/config")
    def public_config(uid: int):
        inbound: dict[str, list[dict[str, Any]]] = {}
        for item in notifications.apps.inbound_declarations():
            inbound.setdefault(item.app_id, []).append(
                {"path": item.path, "prefix": item.prefix, "fallback": item.is_fallback}
            )
        return jsonify(**channels.public_config(channel_config), inbound=inbound)

    @user_route("/history")
    def history(uid: int):
        limit = request.args.get("limit", "100")
        if not limit.isdigit():
            raise NotificationError("limit must be a number")
        return jsonify(notifications=notifications.list_notifications(user_id=uid, limit=int(limit)))

    @user_route("/test", methods=["POST"])
    def send_test(uid: int):
        payload = body()
        item = notifications.send(
            user_id=uid, app_id="default",
            title=str(payload.get("title") or "测试通知"),
            body=str(payload.get("body") or "这是一条来自 MoEngine 的测试通知。"),
        )
        return jsonify(notification=item), 201

    @user_route("/endpoints", methods=["GET", "POST"])
    def endpoints(uid: int):
        if request.method == "POST":
            payload = body()
            endpoint = notifications.register_endpoint(
                user_id=uid, app_id="moengine-console",
                channel=str(payload.get("channel", "")),
                device_name=str(payload.get("device_name", "")),
                endpoint=payload.get("endpoint") if isinstance(payload.get("endpoint"), dict) else {},
                channel_instance_id=str(payload.get("channel_instance_id", "default")),
            )
            return jsonify(endpoint=endpoint), 201
        return jsonify(endpoints=notifications.list_endpoints(user_id=uid))

    @user_route("/endpoints/<endpoint_id>", methods=["PATCH", "DELETE"])
    def endpoint(uid: int, endpoint_id: str):
        with database.reading() as connection:
            row = connection.execute(
                "SELECT channel, endpoint_json FROM notification_endpoints WHERE id = ? AND user_id = ?",
                (endpoint_id, uid),
            ).fetchone()
        if row is None:
            return jsonify(error="not_found", message="endpoint not found"), 404
        endpoint_data = json.loads(row["endpoint_json"])
        if request.method == "DELETE":
            notifications.delete_endpoint(user_id=uid, endpoint_id=endpoint_id)
            if row["channel"] == "ilink":
                ilink.remove_bot(str(endpoint_data.get("bot_user_id", "")))
            elif row["channel"] == "telegram":
                telegram.remove_bot_for_user(uid, str(endpoint_data.get("bot_token", "")))
            return "", 204
        payload = body()
        item = notifications.update_endpoint(
            user_id=uid, endpoint_id=endpoint_id,
            device_name=optional_string(payload.get("device_name")),
            enabled=payload.get("enabled") if isinstance(payload.get("enabled"), bool) else None,
            keep_alive=payload.get("keep_alive") if isinstance(payload.get("keep_alive"), bool) else None,
        )
        if row["channel"] == "telegram":
            telegram.sync_bot(str(endpoint_data.get("bot_token", "")))
        return jsonify(endpoint=item)

    @user_route("/endpoints/<endpoint_id>/routes", methods=["GET", "POST"])
    def routes(uid: int, endpoint_id: str):
        if request.method == "POST":
            payload = body()
            route = notifications.create_route(
                user_id=uid, endpoint_id=endpoint_id,
                prefix=optional_string(payload.get("prefix")),
                target_app_id=str(payload.get("target_app_id", "")),
                handler_name=str(payload.get("path") or payload.get("handler_name") or ""),
                strip_prefix=payload.get("strip_prefix") is not False,
                is_fallback=payload.get("is_fallback") is True,
            )
            return jsonify(route=route), 201
        return jsonify(routes=notifications.list_routes(user_id=uid, endpoint_id=endpoint_id))

    @user_route("/routes/<route_id>", methods=["PATCH", "DELETE"])
    def route(uid: int, route_id: str):
        if request.method == "DELETE":
            notifications.delete_route(user_id=uid, route_id=route_id)
            return "", 204
        payload = body()
        item = notifications.update_route(
            user_id=uid, route_id=route_id,
            prefix=optional_string(payload.get("prefix")),
            target_app_id=optional_string(payload.get("target_app_id")),
            handler_name=optional_string(payload.get("path") or payload.get("handler_name")),
            strip_prefix=payload.get("strip_prefix") if isinstance(payload.get("strip_prefix"), bool) else None,
            enabled=payload.get("enabled") if isinstance(payload.get("enabled"), bool) else None,
        )
        return jsonify(route=item)

    @user_route("/delivery-settings", methods=["GET", "PUT", "DELETE"])
    def delivery_settings(uid: int):
        payload = body()
        if request.method == "PUT":
            source = notifications.replace_delivery_preferences(
                user_id=uid, app_id=str(payload.get("app_id", "")),
                endpoints=payload.get("endpoints") if isinstance(payload.get("endpoints"), dict) else {},
            )
            return jsonify(source=source)
        if request.method == "DELETE":
            notifications.delete_delivery_preferences(user_id=uid, app_id=str(payload.get("app_id", "")))
            return "", 204
        return jsonify(**notifications.list_delivery_settings(user_id=uid))

    @user_route("/quick-endpoint", methods=["GET", "POST"])
    def quick_endpoint(uid: int):
        item = (
            notifications.rotate_quick_endpoint(user_id=uid)
            if request.method == "POST"
            else notifications.get_quick_endpoint(user_id=uid)
        )
        return jsonify(endpoint=item)

    @user_route("/ilink/qr")
    def ilink_qr(uid: int):
        try:
            qr = fetch_ilink_qr(ilink_base_url)
        except Exception as exc:
            return jsonify(error="ilink_error", message=str(exc)), 502
        return jsonify(**qr, base_url=ilink_base_url)

    @user_route("/ilink/qr/<path:qrcode>/status")
    def ilink_qr_status(uid: int, qrcode: str):
        try:
            status = poll_ilink_qr(ilink_base_url, qrcode)
        except Exception as exc:
            return jsonify(error="ilink_error", message=str(exc)), 502
        return jsonify(**status)

    @user_route("/ilink/bind", methods=["POST"])
    def ilink_bind(uid: int):
        payload = body()
        token = str(payload.get("bot_token", ""))
        bot_id = str(payload.get("ilink_bot_id", ""))
        bot_user_id = str(payload.get("ilink_user_id", ""))
        base_url = str(payload.get("base_url", "") or ilink_base_url)
        if not token or not bot_id or not bot_user_id:
            return jsonify(error="invalid_request", message="bot credentials are incomplete"), 400
        device_name = optional_string(payload.get("device_name")) or f"微信 iLink · {bot_id}"
        if len(device_name) > 120:
            return jsonify(error="invalid_request", message="device_name is too long"), 400
        try:
            endpoint_id, created = ilink.add_bot(
                bot_user_id, token=token, base_url=base_url, account_id=bot_id,
                user_id=uid, device_name=device_name, keep_alive=True,
            )
        except Exception as exc:
            return jsonify(error="ilink_error", message=str(exc)), 502
        if created:
            notifications._ensure_declared_routes_for_endpoint(endpoint_id)
        endpoint = next(
            (item for item in notifications.list_endpoints(user_id=uid) if item["id"] == endpoint_id), None
        )
        return jsonify(endpoint=endpoint), 201

    @user_route("/telegram/botinfo")
    def telegram_botinfo(uid: int):
        token = optional_string(request.args.get("token"))
        if not token:
            return jsonify(error="invalid_request", message="bot token is required"), 400
        try:
            info = telegram.get_me(token)
        except Exception as exc:
            return jsonify(error="telegram_error", message=str(exc)), 502
        return jsonify(**info)

    @user_route("/telegram/bind", methods=["POST"])
    def telegram_bind(uid: int):
        payload = body()
        token = str(payload.get("bot_token", "")).strip()
        if not token:
            return jsonify(error="invalid_request", message="bot token is required"), 400
        device_name = optional_string(payload.get("device_name")) or "Telegram Bot"
        if len(device_name) > 120:
            return jsonify(error="invalid_request", message="device_name is too long"), 400
        try:
            result = telegram.issue_bind_code(token, uid, device_name)
        except Exception as exc:
            return jsonify(error="telegram_error", message=str(exc)), 502
        return jsonify(**result), 201

    return app


def _wechat_text_reply(to_user: str, from_user: str, content: str) -> str:
    return (
        "<xml>"
        f"<ToUserName><![CDATA[{to_user}]]></ToUserName>"
        f"<FromUserName><![CDATA[{from_user}]]></FromUserName>"
        f"<CreateTime>{int(time.time())}</CreateTime>"
        "<MsgType><![CDATA[text]]></MsgType>"
        f"<Content>{xml_escape(content)}</Content>"
        "</xml>"
    )


logging.getLogger("werkzeug").setLevel(logging.WARNING)
