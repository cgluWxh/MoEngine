from __future__ import annotations

import unittest
from concurrent.futures import ThreadPoolExecutor

from server.auth import AuthService, InvalidAuthorizationCode, InvalidCredentials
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


if __name__ == "__main__":
    unittest.main()
