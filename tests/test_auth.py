from __future__ import annotations

import unittest
import time
from concurrent.futures import ThreadPoolExecutor

from server.auth import (
    AuthService,
    InvalidAccountAuthCode,
    InvalidAuthorizationCode,
    InvalidCredentials,
)
from tests.helpers import TemporaryDatabase


class AuthServiceTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = TemporaryDatabase()
        self.temporary.add_user()
        self.auth = AuthService(self.temporary.database)

    def tearDown(self) -> None:
        self.temporary.close()

    def test_login_authenticate_and_revoke(self) -> None:
        token = self.auth.login("alice", "secret", device_name="test")
        principal = self.auth.authenticate(token)

        self.assertIsNotNone(principal)
        assert principal is not None
        self.assertEqual(principal.user_id, 1)
        self.assertTrue(self.auth.revoke(principal.token_id, principal.user_id))
        self.assertIsNone(self.auth.authenticate(token))

    def test_parallel_authentication_serializes_last_used_updates(self) -> None:
        token = self.auth.login("alice", "secret", device_name="parallel-test")
        with ThreadPoolExecutor(max_workers=12) as executor:
            principals = list(executor.map(self.auth.authenticate, [token] * 48))
        self.assertTrue(all(principal is not None for principal in principals))

    def test_invalid_password_is_rejected(self) -> None:
        with self.assertRaises(InvalidCredentials):
            self.auth.login("alice", "wrong")

    def test_authorization_code_is_bound_and_expires(self) -> None:
        code = self.auth.issue_authorization_code(
            user_id=1,
            app_id="notekit",
            callback_url="http://localhost:3000/v2/bootstrap.html",
            ttl_seconds=120,
        )
        with self.assertRaises(InvalidAuthorizationCode):
            self.auth.exchange_authorization_code(
                code,
                app_id="another-app",
                callback_url="http://localhost:3000/v2/bootstrap.html",
            )

        expired = self.auth.issue_authorization_code(
            user_id=1,
            app_id="notekit",
            callback_url="http://localhost:3000/v2/bootstrap.html",
            ttl_seconds=-1,
        )
        with self.assertRaises(InvalidAuthorizationCode):
            self.auth.exchange_authorization_code(
                expired,
                app_id="notekit",
                callback_url="http://localhost:3000/v2/bootstrap.html",
            )

    def test_account_auth_code_registers_once_and_is_deleted(self) -> None:
        code, expires_at = self.auth.create_account_auth_code()
        self.assertGreaterEqual(expires_at, int(time.time()) + 86399)
        self.assertFalse(self.auth.account_auth_code_user_exists(code, "bob"))
        self.assertEqual(
            self.auth.consume_account_auth_code(code, "bob", "new-secret"),
            "registered",
        )
        self.assertEqual(self.auth.login("bob", "new-secret")[:3], "ne_")
        with self.assertRaises(InvalidAccountAuthCode):
            self.auth.account_auth_code_user_exists(code, "bob")

    def test_account_auth_code_changes_password_and_revokes_tokens(self) -> None:
        old_token = self.auth.login("alice", "secret")
        old_sso_version = self.auth.get_sso_version(1)
        code, _ = self.auth.create_account_auth_code()
        self.assertTrue(self.auth.account_auth_code_user_exists(code, "alice"))
        self.assertEqual(
            self.auth.consume_account_auth_code(code, "alice", "new-secret"),
            "password_changed",
        )
        self.assertIsNone(self.auth.authenticate(old_token))
        self.assertEqual(self.auth.get_sso_version(1), old_sso_version + 1)
        with self.assertRaises(InvalidCredentials):
            self.auth.login("alice", "secret")
        self.assertTrue(self.auth.login("alice", "new-secret").startswith("ne_"))

    def test_account_auth_code_is_atomic_under_concurrent_use(self) -> None:
        code, _ = self.auth.create_account_auth_code()

        def consume(username: str) -> str:
            try:
                return self.auth.consume_account_auth_code(code, username, "new-secret")
            except InvalidAccountAuthCode:
                return "invalid"

        with ThreadPoolExecutor(max_workers=2) as executor:
            results = list(executor.map(consume, ("bob", "carol")))
        self.assertEqual(sorted(results), ["invalid", "registered"])

    def test_expired_account_auth_codes_are_rejected_and_purged(self) -> None:
        code, _ = self.auth.create_account_auth_code()
        with self.temporary.database.transaction() as connection:
            connection.execute("UPDATE account_auth_codes SET expires_at = 1")
        with self.assertRaises(InvalidAccountAuthCode):
            self.auth.account_auth_code_user_exists(code, "bob")
        self.assertEqual(self.auth.purge_expired_account_auth_codes(now=2), 1)


if __name__ == "__main__":
    unittest.main()
