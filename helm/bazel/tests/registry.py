# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""A writable in-memory OCI distribution registry on 127.0.0.1, for publication tests.

Like a distribution registry, it refuses a manifest whose blobs or child manifests are
not in its repository. Nothing leaves the loopback interface.
"""

import hashlib
import http.server
import json
import re
import threading
import urllib.parse
import uuid

WRITES = ("POST", "PUT", "PATCH", "DELETE")


class Registry:
    """A writable OCI distribution registry in memory on 127.0.0.1.

    repositories maps a name to its blobs and manifests by digest and its tags; only write
    requests change it. requests lists each (method, path) received. Unknown names, tags and
    digests get 404 with an OCI error body. failures maps a repository name to a status that
    every manifest request for it gets instead, to stand for a refused login or a broken
    registry. write_failures maps a repository name to a status that only its manifest PUT
    requests get, before any manifest or tag changes, to stand for a push that fails after
    the blobs were uploaded.
    """

    def __init__(self):
        """Creates empty registry state and binds the server to a free loopback port; __enter__ starts it."""
        registry = self
        self.repositories, self.uploads, self.requests, self.failures = {}, {}, [], {}
        self.write_failures = {}
        self.lock = threading.Lock()

        class Handler(http.server.BaseHTTPRequestHandler):
            """Serves the OCI distribution API subset that ORAS and Helm use against the registry state."""

            def log_message(self, *args):
                """Keeps per-request logging out of test output."""
                pass

            def do_HEAD(self):
                """Answers like GET, without a response body."""
                self.handle_request(False)

            def do_GET(self):
                """Answers the version check or reads a manifest or blob."""
                self.handle_request(True)

            def do_POST(self):
                """Starts a blob upload."""
                self.handle_request(True)

            def do_PUT(self):
                """Stores a manifest, or finishes a blob upload."""
                self.handle_request(True)

            def do_PATCH(self):
                """Appends a chunk to a blob upload."""
                self.handle_request(True)

            def handle_request(self, body):
                """Records the request and routes it under the registry lock; body says whether to send content."""
                url = urllib.parse.urlsplit(self.path)
                query = urllib.parse.parse_qs(url.query)
                data = self.rfile.read(int(self.headers.get("Content-Length") or 0)) if self.command in WRITES else b""
                with registry.lock:
                    registry.requests.append((self.command, url.path))
                    self.route(url.path, query, data, body)

            def route(self, path, query, data, body):
                """Dispatches an API path to the version check, uploads, manifests or blobs, applying failures."""
                if path in ("/v2", "/v2/"):
                    return self.reply(200, body, b"{}")
                match = re.fullmatch(r"/v2/(.+?)/(blobs/uploads|manifests|blobs)/(.*)", path)
                if not match:
                    return self.error(404, "NAME_UNKNOWN", body)
                name, kind, reference = match.groups()
                repository = registry.repositories.get(name)
                if kind == "manifests" and name in registry.failures:
                    return self.error(registry.failures[name], "DENIED", body)
                if kind == "blobs/uploads":
                    return self.upload(name, reference, query, data)
                if self.command == "PUT" and kind == "manifests":
                    if name in registry.write_failures:
                        return self.error(registry.write_failures[name], "DENIED", body)
                    return self.put_manifest(name, reference, data, body)
                if repository is None:
                    return self.error(404, "NAME_UNKNOWN", body)
                if kind == "manifests":
                    digest = repository["tags"].get(reference, reference)
                    if digest not in repository["manifests"]:
                        return self.error(404, "MANIFEST_UNKNOWN", body)
                    media_type, content = repository["manifests"][digest]
                    return self.reply(200, body, content, media_type, digest)
                if reference not in repository["blobs"]:
                    return self.error(404, "BLOB_UNKNOWN", body)
                return self.reply(200, body, repository["blobs"][reference], "application/octet-stream", reference)

            def put_manifest(self, name, reference, data, body):
                """Stores a manifest whose referenced blobs and child manifests exist, and tags it unless by digest."""
                document = json.loads(data)
                known = registry.repositories.get(name, {"blobs": {}, "manifests": {}})
                blobs = ([document["config"]] if "config" in document else []) + document.get("layers", [])
                missing = [d for d in blobs if d["digest"] not in known["blobs"]]
                missing += [d for d in document.get("manifests", []) if d["digest"] not in known["manifests"]]
                if missing:
                    return self.error(400, "MANIFEST_BLOB_UNKNOWN", body)
                repository = registry.repositories.setdefault(name, {"blobs": {}, "manifests": {}, "tags": {}})
                digest = "sha256:" + hashlib.sha256(data).hexdigest()
                repository["manifests"][digest] = (self.headers["Content-Type"], data)
                if not reference.startswith("sha256:"):
                    repository["tags"][reference] = digest
                return self.reply(201, False, b"", digest=digest, location=f"/v2/{name}/manifests/{digest}")

            def upload(self, name, session, query, data):
                """Handles a blob upload session, checking the final content against its digest."""
                if self.command == "POST":
                    session = uuid.uuid4().hex
                    registry.uploads[session] = data
                else:
                    if session not in registry.uploads:
                        return self.error(404, "BLOB_UPLOAD_UNKNOWN", self.command != "HEAD")
                    registry.uploads[session] += data
                digest = query.get("digest", [None])[0]
                if digest is None:
                    size = len(registry.uploads[session])
                    headers = {"Range": f"0-{max(size - 1, 0)}", "Docker-Upload-UUID": session}
                    return self.reply(202, False, b"", location=f"/v2/{name}/blobs/uploads/{session}", headers=headers)
                content = registry.uploads.pop(session)
                if "sha256:" + hashlib.sha256(content).hexdigest() != digest:
                    return self.error(400, "DIGEST_INVALID", True)
                repository = registry.repositories.setdefault(name, {"blobs": {}, "manifests": {}, "tags": {}})
                repository["blobs"][digest] = content
                return self.reply(201, False, b"", digest=digest, location=f"/v2/{name}/blobs/{digest}")

            def error(self, status, code, body):
                """Replies with an OCI error body for code."""
                message = {"code": code, "message": f"{code.lower().replace('_', ' ')}", "detail": self.path}
                self.reply(status, body, json.dumps({"errors": [message]}).encode())

            def reply(self, status, body, data, media_type="application/json", digest=None, location=None, headers={}):
                """Sends a status, headers and, when body is true, the data."""
                self.send_response(status)
                self.send_header("Content-Type", media_type)
                self.send_header("Content-Length", str(len(data)))
                if digest:
                    self.send_header("Docker-Content-Digest", digest)
                if location:
                    self.send_header("Location", location)
                for key, value in headers.items():
                    self.send_header(key, value)
                self.end_headers()
                if body:
                    self.wfile.write(data)

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.host = f"127.0.0.1:{self.server.server_address[1]}"

    def __enter__(self):
        """Starts serving in a daemon thread."""
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        return self

    def __exit__(self, *args):
        """Stops the server and closes its socket."""
        self.server.shutdown()
        self.server.server_close()

    def repository_names(self):
        """The repositories that have received content."""
        with self.lock:
            return set(self.repositories)

    def tag(self, repository, tag):
        """The digest that a tag in repository holds, or None."""
        with self.lock:
            return self.repositories.get(repository, {"tags": {}})["tags"].get(tag)

    def mark(self):
        """A position in the request log, for since()."""
        with self.lock:
            return len(self.requests)

    def since(self, mark):
        """The (method, path) requests received after mark."""
        with self.lock:
            return self.requests[mark:]
