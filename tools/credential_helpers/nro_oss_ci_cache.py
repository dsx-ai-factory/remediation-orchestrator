#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Bazel credential helper for the CI remote cache.

Requests a GitHub Actions OIDC token for the cache, which needs the job's
id-token: write permission. Without a token, Bazel sends no credentials, the
cache rejects the request and CI builds on the runner.
"""

import base64
import json
import os
import sys
import time
import urllib.parse
import urllib.request

AUDIENCE = "https://cache.nro-oss-ci.nvidia.com"


def credentials():
    request = urllib.request.Request(
        os.environ["ACTIONS_ID_TOKEN_REQUEST_URL"] + "&audience=" + urllib.parse.quote(AUDIENCE, safe=""),
        headers={"Authorization": "Bearer " + os.environ["ACTIONS_ID_TOKEN_REQUEST_TOKEN"]},
    )
    with urllib.request.urlopen(request, timeout=5) as response:
        token = json.load(response)["value"]
    payload = token.split(".")[1]
    claims = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
    # Bazel asks again before the token expires.
    expires = time.gmtime(claims["exp"] - 60)
    return {"headers": {"Authorization": ["Bearer " + token]}, "expires": time.strftime("%Y-%m-%dT%H:%M:%SZ", expires)}


def main():
    try:
        response = credentials()
    except Exception as error:
        print(f"No token for the remote cache: {error!r}", file=sys.stderr)
        response = {"headers": {}}
    json.dump(response, sys.stdout)
    return 0


if __name__ == "__main__":
    sys.exit(main())
