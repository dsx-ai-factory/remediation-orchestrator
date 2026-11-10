# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import base64
import contextlib
import io
import json
import os
import unittest
from unittest.mock import patch
import urllib.error

import nro_oss_ci_cache

ENVIRONMENT = {
    "ACTIONS_ID_TOKEN_REQUEST_URL": "https://token.example.com/request?api-version=2.0",
    "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "request-token-fixture",
}
# An unsigned token whose payload expires at 2026-11-03T12:01:00Z.
PAYLOAD = base64.urlsafe_b64encode(json.dumps({"exp": 1793707260}).encode()).decode().rstrip("=")
TOKEN = f"header.{PAYLOAD}.signature"


class CredentialHelperTest(unittest.TestCase):
    def setUp(self):
        self.stdout = io.StringIO()
        self.stderr = io.StringIO()
        self.stack = contextlib.ExitStack()
        self.addCleanup(self.stack.close)
        self.stack.enter_context(contextlib.redirect_stdout(self.stdout))
        self.stack.enter_context(contextlib.redirect_stderr(self.stderr))
        self.urlopen = self.stack.enter_context(patch.object(nro_oss_ci_cache.urllib.request, "urlopen"))
        self.urlopen.return_value.__enter__.return_value = io.StringIO(json.dumps({"value": TOKEN}))

    def invoke(self, environment):
        with patch.dict(os.environ, environment, clear=True):
            self.assertEqual(nro_oss_ci_cache.main(), 0)
        return json.loads(self.stdout.getvalue())

    def test_token(self):
        self.assertEqual(
            self.invoke(ENVIRONMENT),
            {"headers": {"Authorization": ["Bearer " + TOKEN]}, "expires": "2026-11-03T12:00:00Z"},
        )
        request = self.urlopen.call_args.args[0]
        self.assertEqual(
            request.full_url,
            ENVIRONMENT["ACTIONS_ID_TOKEN_REQUEST_URL"] + "&audience=https%3A%2F%2Fcache.nro-oss-ci.nvidia.com",
        )
        self.assertEqual(request.get_header("Authorization"), "Bearer request-token-fixture")

    def test_missing_environment(self):
        self.assertEqual(self.invoke({}), {"headers": {}})
        self.urlopen.assert_not_called()
        self.assertIn("ACTIONS_ID_TOKEN_REQUEST_URL", self.stderr.getvalue())

    def test_failed_request(self):
        self.urlopen.side_effect = urllib.error.HTTPError("https://token.example.com", 500, "Server Error", {}, None)
        self.assertEqual(self.invoke(ENVIRONMENT), {"headers": {}})
        self.assertIn("500", self.stderr.getvalue())
        self.assertNotIn("request-token-fixture", self.stderr.getvalue())


if __name__ == "__main__":
    unittest.main()
