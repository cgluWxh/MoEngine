from __future__ import annotations

import hmac
import secrets
import time
from dataclasses import asdict
from pathlib import Path
from typing import Any
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit

from flask import Flask, jsonify, redirect, render_template, request, send_file, session

from server.apps import build_registry
from server.apps.base import ActionContext, Application
from server.auth import (
    AuthService,
    InvalidAuthorizationCode,
    InvalidCredentials,
    Principal,
    TokenGrant,
    UserIdentity,
)
from server.config import EngineConfig
from server.db import Database
from server.files import FileError, FileNotFound, FileStore
from server.records import AccessDenied, RecordError, RecordStore, RecordWrite, SpaceNotFound


def create_app(config: EngineConfig | None = None) -> Flask:
    engine_config = config or EngineConfig.for_data_dir(Path.cwd() / "data")
    database = Database(engine_config.database_path)
    database.initialize()
    registry = build_registry()
    auth = AuthService(database, token_ttl_days=engine_config.token_ttl_days)
    records = RecordStore(database, max_batch_size=engine_config.sync_max_batch_size)
    files = FileStore(database, engine_config.data_dir, records)

    app = Flask(__name__)
    app.secret_key = engine_config.sso_secret_key or _load_or_create_sso_secret(
        engine_config.data_dir
    )
    app.config.update(
        SESSION_COOKIE_NAME="moengine_sso",
        SESSION_COOKIE_HTTPONLY=True,
        SESSION_COOKIE_SAMESITE="Lax",
        SESSION_COOKIE_SECURE=engine_config.sso_cookie_secure,
    )
    app.extensions["engine_config"] = engine_config
    app.extensions["database"] = database
    app.extensions["app_registry"] = registry
    app.extensions["auth_service"] = auth
    app.extensions["record_store"] = records
    app.extensions["file_store"] = files

    allowed_origins = {
        origin
        for application in registry.all()
        for origin in application.config.origins
    }

    @app.after_request
    def apply_cors(response):
        origin = request.headers.get("Origin")
        if origin in allowed_origins:
            response.headers["Access-Control-Allow-Origin"] = origin
            response.headers["Vary"] = "Origin"
            response.headers["Access-Control-Allow-Headers"] = "Authorization, Content-Type"
            response.headers["Access-Control-Allow-Methods"] = "GET, POST, DELETE, OPTIONS"
        return response

    @app.get("/health")
    def health():
        return jsonify(status="ok")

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
        return jsonify(_grant_payload(user, grant, application))

    @app.route("/auth/sso", methods=["GET", "POST"])
    def sso_login():
        app_id = request.values.get("app_id", "")
        callback_url = request.values.get("callback_url", "")
        state = request.values.get("state", "")
        try:
            application = registry.get(app_id)
        except KeyError:
            return render_template("sso_error.html", message="未知应用。"), 404
        if callback_url not in application.config.callback_urls:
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
                    callback_url=callback_url,
                    state=state,
                    csrf_token=csrf_token,
                    username=username,
                    error="用户名或密码不正确。",
                ),
                401,
            )
        session.pop("sso_csrf", None)
        session["sso_user_id"] = user.user_id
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
        if callback_url not in application.config.callback_urls:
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
        return jsonify(_grant_payload(user, grant, application))

    @app.get("/api/v1/auth/me")
    def me():
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        return jsonify(user={"id": principal.user_id, "username": principal.username})

    @app.post("/api/v1/auth/logout")
    def logout():
        principal = _principal(auth)
        if principal is None:
            return jsonify(error="unauthorized"), 401
        auth.revoke(principal.token_id, principal.user_id)
        return "", 204

    @app.route("/api/v1/apps/<app_id>/sync", methods=["POST", "OPTIONS"])
    def sync(app_id: str):
        if request.method == "OPTIONS":
            return "", 204
        try:
            registry.get(app_id)
        except KeyError as exc:
            return jsonify(error="unknown_app", message=str(exc)), 404

        payload = _json_object()
        principal = _principal(auth)
        try:
            items = tuple(_parse_record_write(item) for item in payload.get("items", []))
            page = records.sync(
                app_id=app_id,
                principal_user_id=principal.user_id if principal else None,
                space_id=_optional_string(payload.get("space_id")),
                cursor=int(payload.get("cursor", 0)),
                limit=int(payload.get("limit", engine_config.sync_batch_size)),
                items=items,
            )
        except SpaceNotFound as exc:
            return jsonify(error="space_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403
        except (RecordError, TypeError, ValueError) as exc:
            return jsonify(error="invalid_request", message=str(exc)), 400
        return jsonify(asdict(page))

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
            services={"database": database, "records": records},
        )
        result = action.handler(context, _json_object())
        return jsonify(result if result is not None else {})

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
        except (KeyError, FileNotFound, SpaceNotFound) as exc:
            return jsonify(error="file_not_found", message=str(exc)), 404
        except AccessDenied as exc:
            return jsonify(error="forbidden", message=str(exc)), 403

    return app


def _principal(auth: AuthService) -> Principal | None:
    header = request.headers.get("Authorization", "")
    if not header.startswith("Bearer "):
        return None
    return auth.authenticate(header.removeprefix("Bearer ").strip())


def _sso_user(auth: AuthService) -> UserIdentity | None:
    value = session.get("sso_user_id")
    if not isinstance(value, int):
        return None
    user = auth.get_user(value)
    if user is None:
        session.pop("sso_user_id", None)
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
) -> dict[str, Any]:
    return {
        "access_token": grant.access_token,
        "token_type": "Bearer",
        "expires_at": grant.expires_at,
        "bootstrap": {
            "version": 1,
            "generated_at": int(time.time()),
            "engine": {
                "api_base_url": request.host_url.rstrip("/"),
                "sso_login_url": f"{request.host_url.rstrip('/')}/auth/sso",
            },
            "user": {"id": user.user_id, "username": user.username},
            "app": {
                "id": application.id,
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


if __name__ == "__main__":
    create_app().run(host="127.0.0.1", port=4532)
