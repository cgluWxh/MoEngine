from __future__ import annotations

import hashlib
import hmac
import secrets
import sqlite3
import time
from dataclasses import dataclass

from server.db import Database


def legacy_password_hash(password: str) -> str:
    salted = f"nodkitSalt{password}233{password}nodkitSalt"
    return hashlib.sha256(salted.encode("utf-8")).hexdigest()


def token_hash(token: str) -> str:
    return hashlib.sha256(token.encode("utf-8")).hexdigest()


@dataclass(frozen=True, slots=True)
class Principal:
    user_id: int
    username: str
    token_id: int


@dataclass(frozen=True, slots=True)
class UserIdentity:
    user_id: int
    username: str


@dataclass(frozen=True, slots=True)
class TokenGrant:
    access_token: str
    expires_at: int


class InvalidCredentials(ValueError):
    pass


class InvalidAuthorizationCode(ValueError):
    pass


class InvalidAccountAuthCode(ValueError):
    pass


class AuthService:
    def __init__(self, database: Database, *, token_ttl_days: int = 365) -> None:
        self.database = database
        self.token_ttl_days = token_ttl_days

    def login(self, username: str, password: str, *, device_name: str | None = None) -> str:
        _, grant = self.login_grant(username, password, device_name=device_name)
        return grant.access_token

    def login_grant(
        self,
        username: str,
        password: str,
        *,
        device_name: str | None = None,
    ) -> tuple[UserIdentity, TokenGrant]:
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            user = self._verify_credentials(connection, username, password)
            grant = self._create_token(connection, user.user_id, device_name, now)
        return user, grant

    def verify_credentials(self, username: str, password: str) -> UserIdentity:
        with self.database.reading() as connection:
            return self._verify_credentials(connection, username, password)

    def get_user(self, user_id: int) -> UserIdentity | None:
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT id, username FROM users WHERE id = ?",
                (user_id,),
            ).fetchone()
        if row is None:
            return None
        return UserIdentity(user_id=int(row["id"]), username=row["username"])

    def get_sso_version(self, user_id: int) -> int:
        with self.database.reading() as connection:
            row = connection.execute(
                "SELECT version FROM user_sso_versions WHERE user_id = ?",
                (user_id,),
            ).fetchone()
        return int(row["version"]) if row is not None else 1

    def issue_authorization_code(
        self,
        *,
        user_id: int,
        app_id: str,
        callback_url: str,
        ttl_seconds: int,
    ) -> str:
        now = int(time.time())
        code = f"nec_{secrets.token_urlsafe(32)}"
        with self.database.transaction(immediate=True) as connection:
            connection.execute(
                "DELETE FROM authorization_codes WHERE expires_at <= ? OR used_at IS NOT NULL",
                (now,),
            )
            connection.execute(
                """
                INSERT INTO authorization_codes(
                    code_hash, user_id, app_id, callback_url, created_at, expires_at
                ) VALUES (?, ?, ?, ?, ?, ?)
                """,
                (token_hash(code), user_id, app_id, callback_url, now, now + ttl_seconds),
            )
        return code

    def create_account_auth_code(self) -> tuple[str, int]:
        now = int(time.time())
        expires_at = now + 86400
        code = f"nea_{secrets.token_urlsafe(32)}"
        with self.database.transaction(immediate=True) as connection:
            connection.execute(
                "DELETE FROM account_auth_codes WHERE expires_at <= ?",
                (now,),
            )
            connection.execute(
                "INSERT INTO account_auth_codes(code_hash, created_at, expires_at) VALUES (?, ?, ?)",
                (token_hash(code), now, expires_at),
            )
        return code, expires_at

    def account_auth_code_user_exists(self, code: str, username: str) -> bool:
        username = self._validate_account_input(username, password=None)
        now = int(time.time())
        with self.database.reading() as connection:
            valid = connection.execute(
                "SELECT 1 FROM account_auth_codes WHERE code_hash = ? AND expires_at > ?",
                (token_hash(code), now),
            ).fetchone()
            if valid is None:
                raise InvalidAccountAuthCode("Invalid or expired account auth code")
            return connection.execute(
                "SELECT 1 FROM users WHERE username = ?", (username,)
            ).fetchone() is not None

    def consume_account_auth_code(self, code: str, username: str, password: str) -> str:
        username = self._validate_account_input(username, password=password)
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            valid = connection.execute(
                "SELECT 1 FROM account_auth_codes WHERE code_hash = ? AND expires_at > ?",
                (token_hash(code), now),
            ).fetchone()
            if valid is None:
                raise InvalidAccountAuthCode("Invalid or expired account auth code")
            user = connection.execute(
                "SELECT id FROM users WHERE username = ?", (username,)
            ).fetchone()
            password_hash = legacy_password_hash(password)
            if user is None:
                cursor = connection.execute(
                    "INSERT INTO users(username, password_hash, created_at) VALUES (?, ?, ?)",
                    (username, password_hash, now),
                )
                operation = "registered"
                user_id = int(cursor.lastrowid)
            else:
                user_id = int(user["id"])
                connection.execute(
                    "UPDATE users SET password_hash = ? WHERE id = ?",
                    (password_hash, user_id),
                )
                connection.execute("DELETE FROM access_tokens WHERE user_id = ?", (user_id,))
                connection.execute(
                    """
                    INSERT INTO user_sso_versions(user_id, version) VALUES (?, 2)
                    ON CONFLICT(user_id) DO UPDATE SET version = version + 1
                    """,
                    (user_id,),
                )
                operation = "password_changed"
            deleted = connection.execute(
                "DELETE FROM account_auth_codes WHERE code_hash = ?",
                (token_hash(code),),
            )
            if deleted.rowcount != 1:
                raise InvalidAccountAuthCode("Account auth code was already used")
        return operation

    def purge_expired_account_auth_codes(self, *, now: int | None = None) -> int:
        cutoff = int(time.time()) if now is None else now
        with self.database.transaction() as connection:
            cursor = connection.execute(
                "DELETE FROM account_auth_codes WHERE expires_at <= ?", (cutoff,)
            )
            return cursor.rowcount

    @staticmethod
    def _validate_account_input(username: str, *, password: str | None) -> str:
        normalized = username.strip()
        if not normalized or len(normalized) > 64 or any(ord(char) < 32 for char in normalized):
            raise ValueError("Username must be 1 to 64 characters without control characters")
        if password is not None and (len(password) < 8 or len(password) > 1024):
            raise ValueError("Password must be 8 to 1024 characters")
        return normalized

    def exchange_authorization_code(
        self,
        code: str,
        *,
        app_id: str,
        callback_url: str,
        device_name: str | None = None,
    ) -> tuple[UserIdentity, TokenGrant]:
        now = int(time.time())
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                """
                SELECT c.id, c.user_id, u.username
                FROM authorization_codes c
                JOIN users u ON u.id = c.user_id
                WHERE c.code_hash = ?
                  AND c.app_id = ?
                  AND c.callback_url = ?
                  AND c.used_at IS NULL
                  AND c.expires_at > ?
                """,
                (token_hash(code), app_id, callback_url, now),
            ).fetchone()
            if row is None:
                raise InvalidAuthorizationCode("Invalid or expired authorization code")
            updated = connection.execute(
                "UPDATE authorization_codes SET used_at = ? WHERE id = ? AND used_at IS NULL",
                (now, row["id"]),
            )
            if updated.rowcount != 1:
                raise InvalidAuthorizationCode("Authorization code was already used")
            user = UserIdentity(user_id=int(row["user_id"]), username=row["username"])
            grant = self._create_token(connection, user.user_id, device_name, now)
        return user, grant

    def authenticate(self, token: str | None) -> Principal | None:
        if not token:
            return None
        now = int(time.time())
        # Authentication also updates last_used_at. Starting as a deferred
        # read transaction lets parallel requests all acquire a read snapshot
        # and then race while upgrading to a writer, which SQLite reports as
        # SQLITE_BUSY even in WAL mode. Reserve the writer up front so the
        # configured busy timeout can serialize concurrent console requests.
        with self.database.transaction(immediate=True) as connection:
            row = connection.execute(
                """
                SELECT t.id AS token_id, u.id AS user_id, u.username
                FROM access_tokens t
                JOIN users u ON u.id = t.user_id
                WHERE t.token_hash = ?
                  AND t.revoked_at IS NULL
                  AND t.expires_at > ?
                """,
                (token_hash(token), now),
            ).fetchone()
            if row is None:
                return None
            connection.execute(
                "UPDATE access_tokens SET last_used_at = ? WHERE id = ?",
                (now, row["token_id"]),
            )
            return Principal(
                user_id=row["user_id"],
                username=row["username"],
                token_id=row["token_id"],
            )

    def revoke(self, token_id: int, user_id: int) -> bool:
        with self.database.transaction() as connection:
            cursor = connection.execute(
                """
                UPDATE access_tokens
                SET revoked_at = ?
                WHERE id = ? AND user_id = ? AND revoked_at IS NULL
                """,
                (int(time.time()), token_id, user_id),
            )
            return cursor.rowcount == 1

    def purge_expired_authorization_codes(self, *, now: int | None = None) -> int:
        cutoff = int(time.time()) if now is None else now
        with self.database.transaction() as connection:
            cursor = connection.execute(
                "DELETE FROM authorization_codes WHERE expires_at <= ? OR used_at IS NOT NULL",
                (cutoff,),
            )
            return cursor.rowcount

    def _create_token(
        self,
        connection: sqlite3.Connection,
        user_id: int,
        device_name: str | None,
        now: int,
    ) -> TokenGrant:
        token = f"ne_{secrets.token_urlsafe(32)}"
        expires_at = now + self.token_ttl_days * 86400
        connection.execute(
            """
            INSERT INTO access_tokens(
                user_id, token_hash, device_name, created_at, expires_at
            ) VALUES (?, ?, ?, ?, ?)
            """,
            (user_id, token_hash(token), device_name, now, expires_at),
        )
        return TokenGrant(access_token=token, expires_at=expires_at)

    @classmethod
    def _verify_credentials(
        cls,
        connection: sqlite3.Connection,
        username: str,
        password: str,
    ) -> UserIdentity:
        user = connection.execute(
            "SELECT id, username, password_hash FROM users WHERE username = ?",
            (username,),
        ).fetchone()
        if user is None or not cls._password_matches(user["password_hash"], password):
            raise InvalidCredentials("Invalid username or password")
        return UserIdentity(user_id=int(user["id"]), username=user["username"])

    @staticmethod
    def _password_matches(stored: str, supplied: str) -> bool:
        return hmac.compare_digest(stored, legacy_password_hash(supplied)) or hmac.compare_digest(
            stored, supplied
        )


def import_user(
    connection: sqlite3.Connection,
    *,
    user_id: int,
    username: str,
    password_hash: str,
    created_at: int,
) -> None:
    connection.execute(
        """
        INSERT INTO users(id, username, password_hash, created_at)
        VALUES (?, ?, ?, ?)
        ON CONFLICT(id) DO UPDATE SET
            username = excluded.username,
            password_hash = excluded.password_hash
        """,
        (user_id, username, password_hash, created_at),
    )
