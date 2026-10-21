# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

import argparse
import json
import re
from html import unescape
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import unquote, urljoin, urlsplit


class Links(HTMLParser):
    def __init__(self):
        super().__init__()
        self.urls = []

    def handle_starttag(self, tag, attrs):
        for key, value in attrs:
            if value and (
                (tag in {"a", "link"} and key == "href") or (tag in {"script", "img", "source"} and key == "src")
            ):
                self.urls.append(value)


def audit_site(root, site_url):
    root = root.resolve()
    base = urlsplit(site_url)
    base_path = base.path
    if base.scheme not in {"http", "https"} or not base.netloc or not base_path.endswith("/"):
        raise ValueError("site URL must be absolute and end with a slash")
    errors = []
    checked = 0
    pages = list(root.rglob("*.html"))
    for page in pages:
        links = Links()
        links.feed(page.read_text(encoding="utf-8"))
        relative = page.relative_to(root).as_posix()
        page_url = site_url + relative
        for value in links.urls:
            if value.startswith("#"):
                continue
            url = urlsplit(urljoin(page_url, value))
            if url.scheme not in {"http", "https"} or url.netloc != base.netloc:
                continue
            path = unquote(url.path)
            if not path.startswith(base_path):
                errors.append([relative, value, "outside base path"])
                continue
            target = root / path.removeprefix(base_path)
            candidates = [target, target / "index.html"]
            if not target.suffix:
                candidates.append(target.with_suffix(".html"))
            checked += 1
            if not any(candidate.resolve().is_relative_to(root) and candidate.is_file() for candidate in candidates):
                errors.append([relative, value, "missing file"])
    return {
        "pages": len(pages),
        "links_checked": checked,
        "error_count": len(errors),
        "errors": errors[:30],
    }


def main():
    parser = argparse.ArgumentParser(description="Check rendered local links and assets before Pages deployment.")
    parser.add_argument("root", type=Path)
    parser.add_argument("--site-url", required=True)
    parser.add_argument("--scope", type=Path, help="Reviewed documentation scope generated with the projection")
    args = parser.parse_args()
    result = audit_site(args.root, args.site_url)
    if args.scope:
        errors = audit_scope(args.root, args.site_url, json.loads(args.scope.read_text(encoding="utf-8")))
        result["scope_errors"] = errors[:30]
        result["error_count"] += len(errors)
    print(json.dumps(result, indent=2))
    return int(not result["pages"] or result["error_count"] != 0)


def audit_scope(root, site_url, scope):
    errors = []
    reference = root / "data/starlark-reference.json"
    swagger = root / "swagger.json"
    if not reference.is_file() or not swagger.is_file():
        return [["reference", "missing generated references"]]
    modules = json.loads(reference.read_text(encoding="utf-8"))["maestroModules"]
    for module in modules:
        if module["name"] not in scope["modules"]:
            errors.append(["reference", "unreviewed module", module["name"]])
    allowed_hosts = set(scope["external_hosts"]) | {urlsplit(site_url).hostname, "localhost", "127.0.0.1"}
    # Inspect prose and code examples as well as clickable links. Static JSON
    # feeds the reference UI directly and must receive the same review as HTML.
    files = list(root.rglob("*.html")) + [reference, swagger, root / "docker-compose.yml"]
    for file in files:
        if not file.is_file():
            errors.append([file.relative_to(root).as_posix(), "missing artifact"])
            continue
        content = unescape(file.read_text(encoding="utf-8"))
        for url in set(re.findall(r"https?://[^\s\"'<>`\\]+", content)):
            host = urlsplit(url).hostname
            if re.fullmatch(r"\$[a-z_][a-z0-9_]*", host or ""):
                continue  # Shell-variable placeholders are not service addresses.
            if host not in allowed_hosts and host != "example.com" and not (host or "").endswith(".example.com"):
                # Do not echo a possibly credential-bearing URL in CI logs.
                errors.append([file.relative_to(root).as_posix(), "unreviewed URL host", host])
    return errors


if __name__ == "__main__":
    raise SystemExit(main())
