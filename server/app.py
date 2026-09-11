from __future__ import annotations

import hmac
import hashlib
import json
import secrets
import time
from dataclasses import asdict
from datetime import timedelta
from pathlib import Path
from typing import Any
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit
from xml.etree import ElementTree
from xml.sax.saxutils import escape as xml_escape

from flask import Flask, jsonify, redirect, render_template, request, send_file, session
from werkzeug.exceptions import HTTPException

from server.app_base import ActionContext, Application, HttpContext
from server.app_registry import AppHotReloader, AppReloadError, build_registry
from server.app_reload_flows import AppReloadFlowError, AppReloadFlowManager
from server.auth import (
    AuthService,
    InvalidAccountAuthCode,
    InvalidAuthorizationCode,
    InvalidCredentials,
    Principal,
    TokenGrant,
    UserIdentity,
)
from server.config import EngineConfig
from server.db import Database
from server.files import FileError, FileNotFound, FileStore
from server.grants import AccessGrantStore
from server.hosts import hostname_of
from server.jobs import JobError, JobNotFound, JobStore
from server.ilink import DEFAULT_ILINK_BASE_URL, ILinkRuntime, fetch_ilink_qr, poll_ilink_qr
from server.notifications import (
    ChannelRegistry,
    NotificationError,
    NotificationNotFound,
    NotificationService,
)
from server.runtime import EngineRuntime
from server.records import AccessDenied, RecordError, RecordStore, RecordWrite, SpaceNotFound
from server.realtime import RealtimeHub
from server.settings import SettingError, UserSettingsStore
from server.shares import ShareAccessDenied, ShareError, ShareNotFound, ShareStore
from server.spaces import OwnedSpaceNotFound, SpaceError, SpaceNotFound, SpaceStore
from server.telegram import DEFAULT_TELEGRAM_API_BASE, TelegramRuntime


def create_app(config: EngineConfig | None = None) -> Flask:
    engine_config = config or EngineConfig.for_data_dir(Path.cwd() / "data")
    database = Database(engine_config.database_path)
    database.initialize()
    registry = build_registry(
        engine_config.platform_hostname,
        engine_config.app_hostname_suffix,
    )
    auth = AuthService(database, token_ttl_days=engine_config.token_ttl_days)
    records = RecordStore(database, max_batch_size=engine_config.sync_max_batch_size)
    files = FileStore(database, engine_config.data_dir, records)
    grants = AccessGrantStore()
    shares = ShareStore(database, engine_config.data_dir, grants)
    spaces = SpaceStore(database, grants)
    channels = ChannelRegistry(engine_config.channel_config)
    notifications = NotificationService(database, channels, registry)
    notifications.ensure_quick_endpoints()
    jobs = JobStore(database, registry)
    settings = UserSettingsStore(
        database,
        default_timezone=str(engine_config.channel_config.get("default_timezone", "UTC")),
    )

    app = Flask(__name__)
    app.secret_key = engine_config.sso_secret_key or _load_or_create_sso_secret(
        engine_config.data_dir
    )
    app.config.update(
        SESSION_COOKIE_NAME="moengine_sso",
        SESSION_COOKIE_HTTPONLY=True,
        SESSION_COOKIE_SAMESITE="Lax",
        SESSION_COOKIE_SECURE=engine_config.sso_cookie_secure,
        PERMANENT_SESSION_LIFETIME=timedelta(days=31),
    )
    app.extensions["engine_config"] = engine_config
    app.extensions["database"] = database
    app.extensions["app_registry"] = registry
    app.extensions["auth_service"] = auth
    app.extensions["record_store"] = records
    app.extensions["file_store"] = files
    app.extensions["share_store"] = shares
    app.extensions["space_store"] = spaces
    app.extensions["access_grant_store"] = grants
    app.extensions["channel_registry"] = channels
    app.extensions["notification_service"] = notifications
    app.extensions["job_store"] = jobs
    app.extensions["user_settings"] = settings
    runtime_services = {
        "config": engine_config,
        "auth": auth,
        "database": database,
        "records": records,
        "files": files,
        "shares": shares,
        "spaces": spaces,
        "grants": grants,
        "notifications": notifications,
        "jobs": jobs,
        "user_settings": settings,
    }
    realtime = RealtimeHub(app, registry, runtime_services)
    app.extensions["realtime_hub"] = realtime
    app.extensions["socketio"] = realtime.socketio
    runtime_services["realtime"] = realtime
    notifications.set_runtime_services(runtime_services)
    ilink = ILinkRuntime(database, notifications, channels.ilink())
    telegram = TelegramRuntime(
        database,
        notifications,
        channels.telegram(),
        api_base=str(
            engine_config.channel_config.get("telegram_api_base", DEFAULT_TELEGRAM_API_BASE)
        ),
    )
    runtime = EngineRuntime(engine_config, jobs, notifications, runtime_services, ilink, telegram)
    app.extensions["engine_runtime"] = runtime

    app_reloader = AppHotReloader(registry, runtime_services)
    app.extensions["app_reloader"] = app_reloader
    runtime_services["app_reloader"] = app_reloader
    app_reload_flows = AppReloadFlowManager(app_reloader)
    app.extensions["app_reload_flows"] = app_reload_flows
    runtime_services["app_reload_flows"] = app_reload_flows
    platform_hostname = engine_config.platform_hostname

    @app.before_request
    def dispatch_host():
        hostname = hostname_of(request.host)
        if hostname == platform_hostname:
            return None
        application = registry.app_for_host(hostname)
        if application is None:
            app.logger.warning("Misdirected request host=%s path=%s", hostname, request.path)
            return jsonify(error="misdirected_request"), 421
        handler = application.http_handler
        if handler is None:
            app.logger.warning(
                "Claimed host without handler host=%s app=%s path=%s",
                hostname, application.id, request.path,
            )
            return jsonify(error="not_found"), 404
        header = request.headers.get("Authorization", "")
        principal = _principal(auth) if header.startswith("Bearer ") else None
        context = HttpContext(
            app_id=application.id,
            host=hostname,
            request=request,
            principal=principal,
            services=runtime_services,
        )
        try:
            return handler(context)
        except HTTPException as exc:
            return exc
        except Exception:
            request_id = secrets.token_urlsafe(8)
            app.logger.exception(
                "HTTP handler failed app_id=%s host=%s path=%s request_id=%s",
                application.id, hostname, request.path, request_id,
            )
            return jsonify(error="internal_error", request_id=request_id), 500

    @app.after_request
    def apply_cors(response):
        origin = request.headers.get("Origin")
        if origin is not None and registry.is_origin_allowed(origin):
            response.headers["Access-Control-Allow-Origin"] = origin
            response.headers["Vary"] = "Origin"
            response.headers["Access-Control-Allow-Headers"] = "Authorization, Content-Type"
            response.headers["Access-Control-Allow-Methods"] = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
        return response

    @app.get("/health")
    def health():
        return jsonify(status="ok")

    @app.get("/")
    def root():
        return redirect("/console/", code=302)

    @app.get("/console/")
    def console_home():
        return render_template("console.html")

    @app.get("/console/sw.js")
    def console_service_worker():
        return app.send_static_file("console-sw.js")

    @app.get("/console/manifest.webmanifest")
    def console_manifest():
        return app.response_class(
            json.dumps(
                {
                    "dir": "ltr",
                    "lang": "zh-CN",
                    "name": "MoEngine",
                    "scope": "/console/",
                    "display": "standalone",
                    "start_url": "/console/",
                    "short_name": "MoEngine",
                    "theme_color": "#fff8fa",
                    "description": "MoEngine 通知中心与控制台",
                    "orientation": "any",
                    "background_color": "#fff8fa",
                    "fcm_sender_id": "310307198082",
                    "icons": [
                        {
                            "src": "/console/maskable-icon.png",
                            "sizes": "512x512",
                            "type": "image/png",
                            "purpose": "maskable",
                        },
                        {
                            "src": "/console/maskable-icon.png",
                            "sizes": "512x512",
                            "type": "image/png",
                            "purpose": "any",
                        },
                    ],
                },
                ensure_ascii=False,
            ),
            mimetype="application/manifest+json",
        )

    @app.get("/console/maskable-icon.png")
    def console_icon():
        return app.send_static_file("maskable-icon.png")

    @app.get("/console/moengine-sdk.js")
    def console_sdk():
        return send_file(
            Path(__file__).resolve().parents[1] / "MoEngineSDK" / "dist" / "index.min.js",
            mimetype="text/javascript",
        )

    @app.get("/console/moengine-sdk.global.js")
    def console_sdk_global():
        return send_file(
            Path(__file__).resolve().parents[1] / "MoEngineSDK" / "dist" / "moengine.min.js",
            mimetype="text/javascript",
        )

    @app.get("/console/sso-callback.html")
    def sso_callback():
        return render_template("sso_callback.html")

    @app.post("/api/v1/auth/login")
    def login():
        payload = _json_object()
        try:
            application = registry.get(str(payload.get("app_id", "")))
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        try:
            user, grant = auth.login_grant(
                str(payload.get("username", "")),
                str(payload.get("password", "")),
                device_name=_optional_string(payload.get("device_name")),
            )
        except InvalidCredentials as exc:
            return jsonify(error="invalid_credentials", message=str(exc)), 401
        return jsonify(_grant_payload(user, grant, application, engine_config))

    @app.get("/auth/account")
    def account_auth_page():
        response = app.make_response(render_template("account_auth.html"))
        response.headers["Cache-Control"] = "no-store"
        response.headers["Referrer-Policy"] = "no-referrer"
        return response

    @app.post("/api/v1/auth/account-auth-code/check")
    def check_account_auth_code():
        payload = _json_object()
        try:
            exists = auth.account_auth_code_user_exists(
                str(payload.get("code", "")), str(payload.get("username", ""))
            )
        except InvalidAccountAuthCode:
            return jsonify(error="invalid_code"), 400
        except ValueError as exc:
            return jsonify(error="invalid_input", message=str(exc)), 400
        response = jsonify(user_exists=exists)
        response.headers["Cache-Control"] = "no-store"
        return response

    @app.post("/api/v1/auth/account-auth-code/consume")
    def consume_account_auth_code():
        payload = _json_object()
        try:
            operation = auth.consume_account_auth_code(
                str(payload.get("code", "")),
                str(payload.get("username", "")),
                str(payload.get("password", "")),
            )
        except InvalidAccountAuthCode:
            return jsonify(error="invalid_code"), 400
        except ValueError as exc:
            return jsonify(error="invalid_input", message=str(exc)), 400
        response = jsonify(operation=operation)
        response.headers["Cache-Control"] = "no-store"
        return response

    @app.route("/auth/sso", methods=["GET", "POST"])
    def sso_login():
        app_id = request.values.get("app_id", "")
        callback_url = request.values.get("callback_url", "")
        state = request.values.get("state", "")
        try:
            application = registry.get(app_id)
        except KeyError:
            return render_template("sso_error.html", message="未知应用。"), 404
        if not _callback_allowed(application, callback_url, engine_config):
            return render_template("sso_error.html", message="回调地址未注册。"), 400
        if not state or len(state) > 1024:
            return render_template("sso_error.html", message="无效的登录 state。"), 400

        if request.method == "GET":
            user = _sso_user(auth)
            if user is not None:
                return _authorization_redirect(
                    auth,
                    engine_config,
                    user,
                    app_id=app_id,
                    callback_url=callback_url,
                    state=state,
                )
            csrf_token = secrets.token_urlsafe(24)
            session["sso_csrf"] = csrf_token
            return render_template(
                "sso_login.html",
                app_id=app_id,
                app_display_name=application.display_name,
                callback_url=callback_url,
                state=state,
                csrf_token=csrf_token,
                username="",
                error=None,
            )

        csrf_token = request.form.get("csrf_token", "")
        expected_csrf = session.get("sso_csrf", "")
        if not expected_csrf or not hmac.compare_digest(csrf_token, expected_csrf):
            return render_template("sso_error.html", message="登录页面已失效，请重新打开。"), 400
        username = request.form.get("username", "")
        try:
            user = auth.verify_credentials(username, request.form.get("password", ""))
        except InvalidCredentials:
            return (
                render_template(
                    "sso_login.html",
                    app_id=app_id,
                    app_display_name=application.display_name,
                    callback_url=callback_url,
                    state=state,
                    csrf_token=csrf_token,
                    username=username,
                    error="用户名或密码不正确。",
                ),
                401,
            )
        session.pop("sso_csrf", None)
        session.permanent = True
        session["sso_user_id"] = user.user_id
        session["sso_version"] = auth.get_sso_version(user.user_id)
        return _authorization_redirect(
            auth,
            engine_config,
            user,
            app_id=app_id,
            callback_url=callback_url,
            state=state,
        )

    @app.post("/api/v1/auth/exchange")
    def exchange_code():
        payload = _json_object()
        app_id = str(payload.get("app_id", ""))
        callback_url = str(payload.get("callback_url", ""))
        try:
            application = registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        if not _callback_allowed(application, callback_url, engine_config):
            return jsonify(error="invalid_callback"), 400
        try:
            user, grant = auth.exchange_authorization_code(
                str(payload.get("code", "")),
                app_id=app_id,
                callback_url=callback_url,
                device_name=_optional_string(payload.get("device_name")),
            )
        except InvalidAuthorizationCode as exc:
            return jsonify(error="invalid_code", message=str(exc)), 400
        return jsonify(_grant_payload(user, grant, application, engine_config))

    @app.get("/api/v1/auth/me")
    def me():
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        return jsonify(user={
            "id": principal.user_id,
            "username": principal.username,
            "is_admin": _is_admin(principal, engine_config),
        })

    @app.get("/api/v1/admin/apps")
    def admin_apps():
        denied = _admin_denied(auth, engine_config)
        if denied is not None:
            return denied
        return jsonify(apps=_admin_app_list(registry))

    @app.post("/api/v1/admin/account-auth-codes")
    def admin_create_account_auth_code():
        denied = _admin_denied(auth, engine_config)
        if denied is not None:
            return denied
        code, expires_at = auth.create_account_auth_code()
        return jsonify(
            url=f"{engine_config.public_origin}/auth/account#code={code}",
            expires_at=expires_at,
        )

    @app.post("/api/v1/admin/apps/detect")
    def admin_detect_apps():
        denied = _admin_denied(auth, engine_config)
        if denied is not None:
            return denied
        try:
            result = app_reloader.detect_app_list_change()
        except AppReloadError as exc:
            return jsonify(error="app_detection_failed", message=str(exc)), 400
        return jsonify(
            changes={
                "added": list(result.added),
                "removed": list(result.removed),
                "unchanged": list(result.unchanged),
            },
            apps=_admin_app_list(registry),
        )

    @app.post("/api/v1/admin/apps/<app_id>/reload")
    def admin_reload_app(app_id: str):
        denied = _admin_denied(auth, engine_config)
        if denied is not None:
            return denied
        try:
            result = app_reloader.reload(app_id)
        except AppReloadError as exc:
            return jsonify(error="app_reload_failed", message=str(exc)), 400
        return jsonify(app=_admin_app_payload(registry, result.current))

    @app.post("/api/v1/admin/apps/<app_id>/reload/<mode>")
    def admin_start_app_reload(app_id: str, mode: str):
        denied = _admin_denied(auth, engine_config)
        if denied is not None:
            return denied
        try:
            flow_id = app_reload_flows.create(app_id, mode)
        except AppReloadFlowError as exc:
            return jsonify(error="app_reload_flow_failed", message=str(exc)), 400
        return jsonify(flow_id=flow_id), 202

    @app.post("/api/v1/admin/apps/install")
    def admin_install_app():
        denied = _admin_denied(auth, engine_config)
        if denied is not None:
            return denied
        payload = _json_object()
        repository_url = payload.get("repository_url")
        if not isinstance(repository_url, str):
            return jsonify(
                error="invalid_repository_url",
                message="repository_url must be a GitHub HTTPS URL",
            ), 400
        try:
            flow_id = app_reload_flows.create_install(repository_url)
        except AppReloadFlowError as exc:
            return jsonify(error="app_install_flow_failed", message=str(exc)), 400
        return jsonify(flow_id=flow_id), 202

    @app.get("/api/v1/notifications/config")
    def notification_public_config():
        inbound_handlers = {
            application.id: [name for name in application.inbound_handlers]
            for application in registry.all()
            if application.inbound_handlers
        }
        return jsonify(
            **channels.public_config(engine_config.channel_config),
            inbound_handlers=inbound_handlers,
        )

    @app.route("/api/v1/user/settings", methods=["GET", "PUT"])
    def user_settings():
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        if request.method == "PUT":
            payload = _json_object()
            timezone = payload.get("timezone")
            if not isinstance(timezone, str):
                return jsonify(error="invalid_request", message="timezone must be a string"), 400
            try:
                settings.set_timezone(principal.user_id, timezone)
            except SettingError as exc:
                return jsonify(error="invalid_request", message=str(exc)), 400
        return jsonify(settings={"timezone": settings.get_timezone_name(principal.user_id)})

    @app.route("/api/v1/notification-delivery-settings", methods=["GET", "PUT", "DELETE"])
    def notification_delivery_settings():
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            if request.method == "PUT":
                payload = _json_object()
                source = notifications.replace_delivery_preferences(
                    user_id=principal.user_id,
                    app_id=str(payload.get("app_id", "")),
                    endpoints=payload.get("endpoints") if isinstance(payload.get("endpoints"), dict) else {},
                )
                return jsonify(source=source)
            if request.method == "DELETE":
                payload = _json_object()
                notifications.delete_delivery_preferences(
                    user_id=principal.user_id,
                    app_id=str(payload.get("app_id", "")),
                )
                return "", 204
            return jsonify(**notifications.list_delivery_settings(user_id=principal.user_id))
        except NotificationNotFound as exc:
            return jsonify(error="not_found", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.get("/api/v1/apps/<app_id>/ilink/qr")
    def ilink_qr(app_id: str):
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        try:
            qr = fetch_ilink_qr(_ilink_base_url(engine_config))
        except Exception as exc:
            return jsonify(error="ilink_error", message=str(exc)), 502
        return jsonify(**qr, base_url=_ilink_base_url(engine_config))

    @app.get("/api/v1/apps/<app_id>/ilink/qr/<path:qrcode>/status")
    def ilink_qr_status(app_id: str, qrcode: str):
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        try:
            status = poll_ilink_qr(_ilink_base_url(engine_config), qrcode)
        except Exception as exc:
            return jsonify(error="ilink_error", message=str(exc)), 502
        return jsonify(**status)

    @app.post("/api/v1/apps/<app_id>/ilink/bind")
    def ilink_bind(app_id: str):
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        payload = _json_object()
        token = str(payload.get("bot_token", ""))
        bot_id = str(payload.get("ilink_bot_id", ""))
        bot_user_id = str(payload.get("ilink_user_id", ""))
        base_url = str(payload.get("base_url", "") or _ilink_base_url(engine_config))
        if not token or not bot_id or not bot_user_id:
            return jsonify(error="invalid_request", message="bot credentials are incomplete"), 400
        device_name = _optional_string(payload.get("device_name")) or f"微信 iLink · {bot_id}"
        if len(device_name) > 120:
            return jsonify(error="invalid_request", message="device_name is too long"), 400
        try:
            _, created = ilink.add_bot(
                bot_user_id,
                token=token,
                base_url=base_url,
                account_id=bot_id,
                user_id=principal.user_id,
                device_name=device_name,
                keep_alive=True,
            )
        except Exception as exc:
            return jsonify(error="ilink_error", message=str(exc)), 502
        if created:
            endpoint_row = next(
                (
                    item for item in notifications.list_endpoints(user_id=principal.user_id)
                    if item["channel"] == "ilink" and item["channel_instance_id"] == bot_user_id
                ),
                None,
            )
            if endpoint_row is not None:
                notifications._ensure_declared_routes_for_endpoint(str(endpoint_row["id"]))
        endpoint = next(
            (
                item for item in notifications.list_endpoints(user_id=principal.user_id)
                if item["channel"] == "ilink" and item["channel_instance_id"] == bot_user_id
            ),
            None,
        )
        return jsonify(endpoint=endpoint), 201

    @app.get("/api/v1/apps/<app_id>/telegram/botinfo")
    def telegram_botinfo(app_id: str):
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        token = _optional_string(request.args.get("token"))
        if not token:
            return jsonify(error="invalid_request", message="bot token is required"), 400
        try:
            info = telegram.get_me(token)
        except Exception as exc:
            return jsonify(error="telegram_error", message=str(exc)), 502
        return jsonify(**info)

    @app.post("/api/v1/apps/<app_id>/telegram/bind")
    def telegram_bind(app_id: str):
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        payload = _json_object()
        token = str(payload.get("bot_token", "")).strip()
        if not token:
            return jsonify(error="invalid_request", message="bot token is required"), 400
        device_name = _optional_string(payload.get("device_name")) or "Telegram Bot"
        if len(device_name) > 120:
            return jsonify(error="invalid_request", message="device_name is too long"), 400
        try:
            result = telegram.issue_bind_code(token, principal.user_id, device_name)
        except Exception as exc:
            return jsonify(error="telegram_error", message=str(exc)), 502
        return jsonify(**result), 201

    @app.route("/api/push/<token>", methods=["GET", "POST"])
    def quick_push(token: str):
        payload = _json_object() if request.is_json else request.values.to_dict()
        title = str(payload.get("title")) if payload.get("title") is not None else None
        body = str(payload.get("body") or payload.get("msg") or "")
        app_id = str(payload.get("app_id") or "default").strip() or "default"
        data = payload.get("data") if isinstance(payload.get("data"), dict) else {}
        for name in ("url", "tag", "icon"):
            value = payload.get(name)
            if isinstance(value, str) and value:
                data[name] = value
        if len(app_id) > 120:
            return jsonify(error="invalid_request", message="app_id is too long"), 400
        try:
            item = notifications.send_quick(
                token=token, app_id=app_id, title=title, body=body, data=data,
            )
            return jsonify(code=0, notification=item)
        except NotificationNotFound as exc:
            return jsonify(error="not_found", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/notification-quick-endpoint", methods=["GET", "POST", "OPTIONS"])
    def notification_quick_endpoint():
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        item = (
            notifications.rotate_quick_endpoint(user_id=principal.user_id)
            if request.method == "POST"
            else notifications.get_quick_endpoint(user_id=principal.user_id)
        )
        return jsonify(endpoint=item)

    @app.route("/inbound/wechat", methods=["GET", "POST"])
    def wechat_inbound():
        token = str(engine_config.channel_config.get("wechat_token", ""))
        signature = request.args.get("signature", "")
        timestamp = request.args.get("timestamp", "")
        nonce = request.args.get("nonce", "")
        expected = hashlib.sha1("".join(sorted((token, timestamp, nonce))).encode()).hexdigest()
        if not token or not hmac.compare_digest(signature, expected):
            return "", 403
        if request.method == "GET":
            return request.args.get("echostr", "")
        try:
            root = ElementTree.fromstring(request.data)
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
            result = notifications.dispatch_inbound(
                endpoint_id=str(row["id"]), channel="wechat",
                external_message_id=message_id, text=content, sender_id=sender,
                raw={"openid": sender, "msg_type": "text"},
            )
            return _wechat_text_reply(sender, recipient, str(result)) if isinstance(result, str) and result else "success"
        except Exception:
            app.logger.exception("WeChat inbound message failed")
            return "success"

    @app.post("/api/v1/auth/logout")
    def logout():
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        auth.revoke(principal.token_id, principal.user_id)
        session.clear()
        return "", 204

    @app.get("/auth/sso/logout")
    def sso_logout():
        session.clear()
        next_url = request.args.get("next", "")
        if next_url:
            try:
                parsed = urlsplit(next_url)
            except ValueError:
                parsed = None
            safe = False
            if parsed is not None:
                if not parsed.scheme and not parsed.netloc and next_url.startswith("/"):
                    safe = True
                elif parsed.scheme in ("http", "https") and parsed.netloc:
                    origin = f"{parsed.scheme}://{parsed.netloc}"
                    safe = (
                        registry.is_origin_allowed(origin)
                        or origin == engine_config.public_origin
                    )
            if safe:
                return redirect(next_url, code=302)
        return redirect("/console/", code=302)

    @app.route("/api/v1/apps/<app_id>/sync", methods=["POST", "OPTIONS"])
    def sync(app_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            application = registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404

        payload = _json_object()
        principal = _principal(auth)
        try:
            items = tuple(_parse_record_write(item) for item in payload.get("items", []))
            read = payload.get("read", True)
            if not isinstance(read, bool):
                raise RecordError("read must be a boolean")
            page = records.sync(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                space_id=_optional_string(payload.get("space_id")),
                cursor=int(payload.get("cursor", 0)),
                limit=int(payload.get("limit", engine_config.sync_batch_size)),
                items=items,
                read=read,
                projector=application.project_record,
                projection_services=runtime_services,
            )
        except SpaceNotFound as exc:
            return jsonify(error="space_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403
        except (RecordError, TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400
        return jsonify(asdict(page))

    @app.get(
        "/api/v1/apps/<app_id>/records/<space_id>/<namespace>/<collection>/<path:record_key>"
    )
    def record_get(app_id: str, space_id: str, namespace: str, collection: str, record_key: str):
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        principal = _principal(auth)
        try:
            result = records.get_record(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                space_id=space_id,
                namespace=namespace,
                collection=collection,
                key=record_key,
            )
        except SpaceNotFound as exc:
            return jsonify(error="space_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403
        if result is None:
            return jsonify(error="record_not_found"), 404
        return jsonify(record=result)

    @app.route("/api/v1/apps/<app_id>/sync/status", methods=["POST", "OPTIONS"])
    def sync_status(app_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404

        payload = _json_object()
        principal = _principal(auth)
        try:
            need_sync = records.needs_sync(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                space_id=_optional_string(payload.get("space_id")),
                cursor=int(payload.get("cursor", 0)),
            )
        except SpaceNotFound as exc:
            return jsonify(error="space_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403
        except (RecordError, TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400
        return jsonify(need_sync=need_sync, server_time=int(time.time()))

    @app.post("/api/v1/apps/<app_id>/actions/<path:action_name>")
    def call_action(app_id: str, action_name: str):
        try:
            application = registry.get(app_id)
            action = application.actions[action_name]
        except KeyError:
            return jsonify(error="action_not_found"), 404

        principal = _principal(auth)
        if action.auth == "user" and principal is None:
            return jsonify(error="unauthorized"), 401
        context = ActionContext(
            app_id=app_id,
            user_id=principal.user_id if principal else None,
            space_id=_optional_string(request.args.get("space_id")),
            services=runtime_services,
        )
        try:
            result = action.handler(context, _json_object())
        except (TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400
        return jsonify(result if result is not None else {})

    @app.route("/api/v1/apps/<app_id>/notifications", methods=["GET", "POST", "OPTIONS"])
    def app_notifications(app_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            if request.method == "POST":
                payload = _json_object()
                item = notifications.send(
                    user_id=principal.user_id, app_id=app_id,
                    title=str(payload.get("title", "")), body=str(payload.get("body", "")),
                    data=payload.get("data") if isinstance(payload.get("data"), dict) else {},
                )
                return jsonify(notification=item), 201
            return jsonify(notifications=notifications.list_notifications(
                user_id=principal.user_id, limit=int(request.args.get("limit", 100))
            ))
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/notification-endpoints", methods=["GET", "POST", "OPTIONS"])
    def notification_endpoints(app_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            if request.method == "POST":
                payload = _json_object()
                endpoint = notifications.register_endpoint(
                    user_id=principal.user_id, app_id=app_id,
                    channel=str(payload.get("channel", "")),
                    device_name=str(payload.get("device_name", "")),
                    endpoint=payload.get("endpoint") if isinstance(payload.get("endpoint"), dict) else {},
                    channel_instance_id=str(payload.get("channel_instance_id", "default")),
                )
                return jsonify(endpoint=endpoint), 201
            return jsonify(endpoints=notifications.list_endpoints(user_id=principal.user_id))
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/notification-endpoints/<endpoint_id>", methods=["PATCH", "DELETE", "OPTIONS"])
    def notification_endpoint(app_id: str, endpoint_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            with database.reading() as connection:
                row = connection.execute(
                    "SELECT channel, endpoint_json FROM notification_endpoints WHERE id = ? AND user_id = ?",
                    (endpoint_id, principal.user_id),
                ).fetchone()
            if row is None:
                return jsonify(error="not_found", message="endpoint not found"), 404
            endpoint_data = json.loads(row["endpoint_json"])
            if request.method == "DELETE":
                notifications.delete_endpoint(user_id=principal.user_id, endpoint_id=endpoint_id)
                if row["channel"] == "ilink":
                    ilink.remove_bot(str(endpoint_data.get("bot_user_id", "")))
                elif row["channel"] == "telegram":
                    telegram.remove_bot_for_user(
                        principal.user_id, str(endpoint_data.get("bot_token", ""))
                    )
                return "", 204
            payload = _json_object()
            item = notifications.update_endpoint(
                user_id=principal.user_id, endpoint_id=endpoint_id,
                device_name=_optional_string(payload.get("device_name")),
                enabled=payload.get("enabled") if isinstance(payload.get("enabled"), bool) else None,
                keep_alive=payload.get("keep_alive") if isinstance(payload.get("keep_alive"), bool) else None,
            )
            if row["channel"] == "telegram":
                telegram.sync_bot(str(endpoint_data.get("bot_token", "")))
            return jsonify(endpoint=item)
        except (KeyError, NotificationNotFound) as exc:
            return jsonify(error="not_found", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/notification-endpoints/<endpoint_id>/routes", methods=["GET", "POST", "OPTIONS"])
    def inbound_routes(app_id: str, endpoint_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            if request.method == "POST":
                payload = _json_object()
                route = notifications.create_route(
                    user_id=principal.user_id, endpoint_id=endpoint_id,
                    prefix=_optional_string(payload.get("prefix")),
                    target_app_id=str(payload.get("target_app_id", "")),
                    handler_name=str(payload.get("handler_name", "message")),
                    strip_prefix=payload.get("strip_prefix") is not False,
                    is_fallback=payload.get("is_fallback") is True,
                )
                return jsonify(route=route), 201
            return jsonify(routes=notifications.list_routes(user_id=principal.user_id, endpoint_id=endpoint_id))
        except (KeyError, NotificationNotFound) as exc:
            return jsonify(error="not_found", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/inbound-routes/<route_id>", methods=["PATCH", "DELETE", "OPTIONS"])
    def inbound_route(app_id: str, route_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            if request.method == "DELETE":
                notifications.delete_route(user_id=principal.user_id, route_id=route_id)
                return "", 204
            payload = _json_object()
            route = notifications.update_route(
                user_id=principal.user_id, route_id=route_id,
                prefix=_optional_string(payload.get("prefix")),
                target_app_id=_optional_string(payload.get("target_app_id")),
                handler_name=_optional_string(payload.get("handler_name")),
                strip_prefix=payload.get("strip_prefix") if isinstance(payload.get("strip_prefix"), bool) else None,
                enabled=payload.get("enabled") if isinstance(payload.get("enabled"), bool) else None,
            )
            return jsonify(route=route)
        except (KeyError, NotificationNotFound) as exc:
            return jsonify(error="not_found", message=str(exc)), 404
        except NotificationError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/jobs", methods=["GET", "POST", "OPTIONS"])
    def app_jobs(app_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            if request.method == "POST":
                payload = _json_object()
                item = jobs.create(
                    app_id=app_id, owner_user_id=principal.user_id,
                    handler_name=str(payload.get("handler_name", "")),
                    schedule_type=str(payload.get("schedule_type", "")),
                    schedule=payload.get("schedule") if isinstance(payload.get("schedule"), dict) else {},
                    payload=payload.get("payload") if isinstance(payload.get("payload"), dict) else {},
                    enabled=payload.get("enabled") is not False,
                )
                return jsonify(job=item), 201
            return jsonify(jobs=jobs.list(app_id=app_id, owner_user_id=principal.user_id))
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        except JobError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/jobs/<job_id>", methods=["GET", "PATCH", "DELETE", "OPTIONS"])
    def app_job(app_id: str, job_id: str):
        if request.method == "OPTIONS": return "", 204
        principal = _principal(auth)
        if principal is None: return jsonify(error="unauthorized"), 401
        try:
            registry.get(app_id)
            if request.method == "DELETE":
                jobs.delete(app_id=app_id, owner_user_id=principal.user_id, job_id=job_id)
                return "", 204
            if request.method == "GET":
                return jsonify(job=jobs.get(app_id=app_id, owner_user_id=principal.user_id, job_id=job_id))
            payload = _json_object()
            item = jobs.update(
                app_id=app_id, owner_user_id=principal.user_id, job_id=job_id,
                schedule_type=_optional_string(payload.get("schedule_type")),
                schedule=payload.get("schedule") if isinstance(payload.get("schedule"), dict) else None,
                payload=payload.get("payload") if isinstance(payload.get("payload"), dict) else None,
                enabled=payload.get("enabled") if isinstance(payload.get("enabled"), bool) else None,
            )
            return jsonify(job=item)
        except (KeyError, JobNotFound) as exc:
            return jsonify(error="not_found", message=str(exc)), 404
        except JobError as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route("/api/v1/apps/<app_id>/files", methods=["GET", "POST", "OPTIONS"])
    def app_files(app_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        principal = _principal(auth)
        try:
            if request.method == "POST":
                upload = request.files.get("file")
                if upload is None:
                    raise FileError("multipart field 'file' is required")
                metadata = _form_json_object("metadata")
                item = files.upload(
                    app_id=app_id,
                    principal_user_id=principal.user_id if principal else None,
                    space_id=_optional_string(request.form.get("space_id")),
                    upload=upload,
                    metadata=metadata,
                )
                return jsonify(file=item), 201
            page = files.list(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                space_id=_optional_string(request.args.get("space_id")),
                limit=int(request.args.get("limit", 100)),
                cursor=_optional_string(request.args.get("cursor")),
                mime_prefix=_optional_string(request.args.get("mime_prefix")),
            )
            return jsonify(asdict(page))
        except SpaceNotFound as exc:
            return jsonify(error="space_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403
        except (FileError, TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route(
        "/api/v1/apps/<app_id>/spaces", methods=["GET", "OPTIONS"]
    )
    def app_spaces(app_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            page = spaces.list_owned(
                app_id=app_id,
                owner_user_id=principal.user_id,
                access_mode=_optional_string(request.args.get("access_mode")),
                kind=_optional_string(request.args.get("kind")),
                query=_optional_string(request.args.get("query")),
                limit=int(request.args.get("limit", 20)),
                cursor=_optional_string(request.args.get("cursor")),
            )
            return jsonify(asdict(page))
        except (SpaceError, TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.route(
        "/api/v1/apps/<app_id>/spaces/<path:space_id>",
        methods=["GET", "DELETE", "OPTIONS"],
    )
    def app_space(app_id: str, space_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        principal = _principal(auth)
        if request.method == "GET":
            try:
                item = spaces.get(
                    app_id=app_id,
                    principal_user_id=principal.user_id if principal else None,
                    space_id=space_id,
                )
                return jsonify(item)
            except SpaceNotFound as exc:
                return jsonify(error="space_not_found", message=str(exc)), 404
            except AccessDenied as exc:
                return jsonify(error="forbidden", message=str(exc)), 403
        if principal is None:
            return jsonify(error="unauthorized"), 401
        try:
            spaces.delete_owned(
                app_id=app_id,
                owner_user_id=principal.user_id,
                space_id=space_id,
            )
            return "", 204
        except OwnedSpaceNotFound as exc:
            return jsonify(error="space_not_found", message=str(exc)), 404

    @app.post("/api/v1/apps/<app_id>/pastes")
    def create_paste(app_id: str):
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        return jsonify(spaces.create_anonymous(app_id=app_id, kind="paste"))

    @app.route(
        "/api/v1/apps/<app_id>/shares/<share_id>",
        methods=["GET", "PUT", "DELETE", "OPTIONS"],
    )
    def app_share(app_id: str, share_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404
        principal = _principal(auth)
        try:
            if request.method == "GET":
                return jsonify(share=shares.get(app_id=app_id, share_id=share_id))
            if principal is None:
                return jsonify(error="unauthorized"), 401
            if request.method == "DELETE":
                shares.delete(
                    app_id=app_id,
                    owner_user_id=principal.user_id,
                    share_id=share_id,
                )
                return "", 204
            payload = _json_object()
            records_payload = payload.get("records")
            file_ids = payload.get("file_ids", [])
            metadata = payload.get("metadata", {})
            if not isinstance(records_payload, list):
                raise ShareError("records must be an array")
            if not isinstance(file_ids, list) or not all(
                isinstance(value, str) for value in file_ids
            ):
                raise ShareError("file_ids must be an array of strings")
            if not isinstance(metadata, dict):
                raise ShareError("metadata must be an object")
            item = shares.replace(
                app_id=app_id,
                owner_user_id=principal.user_id,
                share_id=share_id,
                root_key=str(payload.get("root_key", "")),
                records=records_payload,
                file_ids=file_ids,
                metadata=metadata,
            )
            return jsonify(share=item)
        except ShareNotFound as exc:
            return jsonify(error="share_not_found", message=str(exc)), 404
        except ShareAccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403
        except (ShareError, TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400

    @app.get("/api/v1/apps/<app_id>/shares/<share_id>/files/<file_id>/content")
    def shared_file_content(app_id: str, share_id: str, file_id: str):
        try:
            registry.get(app_id)
            item = shares.file(app_id=app_id, share_id=share_id, file_id=file_id)
            return send_file(
                item.path,
                mimetype=item.metadata["mime_type"],
                as_attachment=False,
                download_name=item.metadata["original_name"],
                conditional=True,
            )
        except (KeyError, ShareNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404

    @app.get("/api/v1/apps/<app_id>/shares/<share_id>/files/content")
    def shared_legacy_file_content(app_id: str, share_id: str):
        try:
            registry.get(app_id)
            item = shares.file_by_legacy_path(
                app_id=app_id,
                share_id=share_id,
                legacy_path=request.args.get("legacy_path", ""),
            )
            return send_file(
                item.path,
                mimetype=item.metadata["mime_type"],
                as_attachment=False,
                download_name=item.metadata["original_name"],
                conditional=True,
            )
        except (KeyError, ShareNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404

    @app.get("/api/v1/apps/<app_id>/files/resolve")
    def resolve_file(app_id: str):
        principal = _principal(auth)
        try:
            registry.get(app_id)
            item = files.resolve_legacy_path(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                legacy_path=request.args.get("legacy_path", ""),
            )
            return jsonify(file=item)
        except (KeyError, FileNotFound, SpaceNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403

    @app.route(
        "/api/v1/apps/<app_id>/files/<file_id>", methods=["GET", "DELETE", "OPTIONS"]
    )
    def app_file(app_id: str, file_id: str):
        if request.method == "OPTIONS":
            return "", 204
        principal = _principal(auth)
        try:
            registry.get(app_id)
            if request.method == "DELETE":
                files.delete(
                    app_id=app_id,
                    principal_user_id=principal.user_id if principal else None,
                    file_id=file_id,
                )
                return "", 204
            item = files.get(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                file_id=file_id,
                wants_write=False,
            )
            return jsonify(file=item)
        except (KeyError, FileNotFound, SpaceNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403

    @app.get("/api/v1/apps/<app_id>/files/<file_id>/content")
    def file_content(app_id: str, file_id: str):
        principal = _principal(auth)
        try:
            registry.get(app_id)
            access_key = request.args.get("access_key", "")
            if principal is None and access_key:
                shared = shares.file(
                    app_id=app_id, share_id=access_key, file_id=file_id
                )
                return send_file(
                    shared.path,
                    mimetype=shared.metadata["mime_type"],
                    as_attachment=False,
                    download_name=shared.metadata["original_name"],
                    conditional=True,
                )
            path, item = files.content_path(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                file_id=file_id,
            )
            return send_file(
                path,
                mimetype=item["mime_type"],
                as_attachment=False,
                download_name=item["original_name"],
                conditional=True,
            )
        except (KeyError, FileNotFound, SpaceNotFound, ShareNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403

    @app.get("/api/v1/apps/<app_id>/files/content")
    def capability_file_by_legacy_path(app_id: str):
        try:
            registry.get(app_id)
            shared = shares.file_by_legacy_path(
                app_id=app_id,
                share_id=request.args.get("access_key", ""),
                legacy_path=request.args.get("legacy_path", ""),
            )
            return send_file(
                shared.path,
                mimetype=shared.metadata["mime_type"],
                as_attachment=False,
                download_name=shared.metadata["original_name"],
                conditional=True,
            )
        except (KeyError, ShareNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404

    @app.get("/<path:path>")
    def platform_catch_all(path: str):
        return jsonify(error="not_found"), 404

    return app


def _principal(auth: AuthService) -> Principal | None:
    header = request.headers.get("Authorization", "")
    if not header.startswith("Bearer "):
        return None
    return auth.authenticate(header.removeprefix("Bearer ").strip())


def _is_admin(principal: Principal, config: EngineConfig) -> bool:
    return principal.user_id in config.admin_user_ids


def _admin_denied(auth: AuthService, config: EngineConfig):
    principal = _principal(auth)
    if principal is None:
        return jsonify(error="unauthorized"), 401
    if not _is_admin(principal, config):
        return jsonify(error="forbidden"), 403
    return None


def _admin_app_payload(registry, application: Application) -> dict[str, Any]:
    revision = registry.revision(application.id)
    return {
        "id": application.id,
        "display_name": application.display_name,
        "loaded_at": registry.loaded_at(application.id),
        "commit_id": revision.commit_id if revision is not None else None,
        "commit_message": revision.commit_message if revision is not None else None,
    }


def _admin_app_list(registry) -> list[dict[str, Any]]:
    reloadable_ids = set(registry.reloadable_modules())
    return [
        _admin_app_payload(registry, application)
        for application in registry.all()
        if application.id in reloadable_ids
    ]


def _ilink_base_url(config: EngineConfig) -> str:
    return str(config.channel_config.get("ilink_base_url", DEFAULT_ILINK_BASE_URL)).rstrip("/")


def _sso_user(auth: AuthService) -> UserIdentity | None:
    value = session.get("sso_user_id")
    if not isinstance(value, int):
        return None
    user = auth.get_user(value)
    version = session.get("sso_version")
    if user is None or not isinstance(version, int) or version != auth.get_sso_version(value):
        session.clear()
        return None
    return user


def _authorization_redirect(
    auth: AuthService,
    config: EngineConfig,
    user: UserIdentity,
    *,
    app_id: str,
    callback_url: str,
    state: str,
):
    code = auth.issue_authorization_code(
        user_id=user.user_id,
        app_id=app_id,
        callback_url=callback_url,
        ttl_seconds=config.authorization_code_ttl_seconds,
    )
    parsed = urlsplit(callback_url)
    query = parse_qsl(parsed.query, keep_blank_values=True)
    query.extend((("code", code), ("state", state)))
    target = urlunsplit(
        (parsed.scheme, parsed.netloc, parsed.path, urlencode(query), parsed.fragment)
    )
    return redirect(target, code=303)


def _grant_payload(
    user: UserIdentity,
    grant: TokenGrant,
    application: Application,
    config: EngineConfig,
) -> dict[str, Any]:
    return {
        "access_token": grant.access_token,
        "token_type": "Bearer",
        "expires_at": grant.expires_at,
        "bootstrap": {
            "version": 1,
            "generated_at": int(time.time()),
            "engine": {
                "api_base_url": config.api_base_url,
                "sso_login_url": config.sso_login_url,
            },
            "user": {
                "id": user.user_id,
                "username": user.username,
                "is_admin": user.user_id in config.admin_user_ids,
            },
            "app": {
                "id": application.id,
                "display_name": application.display_name,
                "client_config": dict(application.config.client_config),
            },
        },
    }


def _load_or_create_sso_secret(data_dir: Path) -> str:
    path = data_dir / ".sso-secret"
    try:
        secret = path.read_text(encoding="utf-8").strip()
    except FileNotFoundError:
        path.parent.mkdir(parents=True, exist_ok=True)
        secret = secrets.token_urlsafe(48)
        path.write_text(secret, encoding="utf-8")
        path.chmod(0o600)
    if not secret:
        raise RuntimeError(f"SSO secret is empty: {path}")
    return secret


def _json_object() -> dict[str, Any]:
    payload = request.get_json(silent=True)
    return payload if isinstance(payload, dict) else {}


def _form_json_object(name: str) -> dict[str, Any]:
    raw = request.form.get(name)
    if not raw:
        return {}
    import json

    value = json.loads(raw)
    if not isinstance(value, dict):
        raise FileError(f"{name} must be a JSON object")
    return value


def _parse_record_write(value: Any) -> RecordWrite:
    if not isinstance(value, dict):
        raise RecordError("Each item must be an object")
    return RecordWrite(
        namespace=value.get("namespace", "default"),
        collection=value.get("collection", "kv"),
        key=value.get("key", ""),
        value=value.get("value"),
        status=value.get("status", 0),
    )


def _optional_string(value: Any) -> str | None:
    return value if isinstance(value, str) and value else None


def _callback_allowed(application: Application, callback_url: str, config: EngineConfig) -> bool:
    if callback_url in application.config.callback_urls:
        return True
    parsed = urlsplit(callback_url)
    # 用户脚本固定回调页：仅允许平台 origin 上的这一个固定路径，无任意路径/任意 origin。
    if (
        parsed.scheme in {"http", "https"}
        and not parsed.fragment
        and f"{parsed.scheme}://{parsed.netloc}" == config.public_origin
        and parsed.path == "/console/sso-callback.html"
    ):
        return True
    if application.id != "moengine-console":
        return False
    return (
        f"{parsed.scheme}://{parsed.netloc}" == config.public_origin
        and parsed.path == "/console/"
        and not parsed.fragment
    )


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


if __name__ == "__main__":
    application = create_app()
    runtime = application.extensions["engine_runtime"]
    socketio = application.extensions["socketio"]
    runtime.start()
    try:
        socketio.run(
            application,
            host="127.0.0.1",
            port=4532,
            debug=False,
            use_reloader=False,
            allow_unsafe_werkzeug=True,
        )
    finally:
        runtime.stop()
