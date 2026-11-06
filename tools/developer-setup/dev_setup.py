#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Create a GitHub fork and a new checkout with signed commits."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

REPOSITORY = "dsx-ai-factory/remediation-orchestrator"
REQUIRED_SCOPES = {"repo", "read:org", "admin:ssh_signing_key", "user:email", "workflow"}
CREDENTIAL_HELPER = "credential.https://github.com.helper"


def run(*command, cwd=None, capture=False, env=None):
    """Keep interactive prompts attached to the terminal and stop on failure."""
    result = subprocess.run(
        list(command),
        cwd=cwd,
        env={**os.environ, **(env or {}), "GH_HOST": "github.com"},
        check=True,
        text=True,
        stdout=subprocess.PIPE if capture else None,
    )
    return result.stdout.strip() if capture else None


def authenticate():
    status = json.loads(
        run("gh", "auth", "status", "--active", "--hostname", "github.com", "--json", "hosts", capture=True)
    )
    accounts = status["hosts"].get("github.com", [])
    # Disable CLI configuration prompts, but keep browser authorization available.
    # This avoids changing the host protocol. Setup installs the Git helper itself after cloning.
    auth_env = {"GH_PROMPT_DISABLED": "1"}
    if not accounts:
        run(
            "gh",
            "auth",
            "login",
            "--hostname",
            "github.com",
            "--web",
            "--skip-ssh-key",
            "--scopes",
            ",".join(sorted(REQUIRED_SCOPES)),
            env=auth_env,
        )
        return
    account = accounts[0]
    if account["state"] != "success":
        raise ValueError(
            "GitHub authentication could not be verified. Run gh auth status --hostname github.com and resolve it before retrying."
        )
    scopes = {scope.strip() for scope in account.get("scopes", "").split(",") if scope.strip()}
    effective_scopes = set(scopes)
    if "user" in scopes:
        effective_scopes.add("user:email")
    if scopes & {"admin:org", "write:org"}:
        effective_scopes.add("read:org")
    if REQUIRED_SCOPES <= effective_scopes:
        return
    if os.environ.get("GH_TOKEN") or os.environ.get("GITHUB_TOKEN"):
        raise ValueError(
            "The environment token needs repo, read:org, admin:ssh_signing_key, user:email, and workflow scopes. Update it or unset GH_TOKEN and GITHUB_TOKEN to use stored GitHub CLI credentials."
        )
    # Carry the observed scopes explicitly in case refresh cannot read them again.
    run(
        "gh",
        "auth",
        "refresh",
        "--hostname",
        "github.com",
        "--scopes",
        ",".join(sorted(scopes | REQUIRED_SCOPES)),
        env=auth_env,
    )


def public_key_identity(key):
    fields = key.split()
    if len(fields) < 2:
        raise ValueError("Expected an SSH public key with a key type and key data.")
    return fields[:2]


def dev_setup(destination, name, email, signing_key):
    destination = Path(destination).expanduser().absolute()
    signing_key = Path(signing_key).expanduser().absolute()
    public_key = Path(f"{signing_key}.pub")
    if not name.strip() or not email.strip():
        raise ValueError("Provide a name and an email verified on your GitHub account.")
    if destination.exists() or destination.is_symlink():
        raise ValueError(f"Checkout already exists: {destination}. Choose a new directory.")
    key_present = signing_key.exists() or signing_key.is_symlink()
    public_present = public_key.exists() or public_key.is_symlink()
    if (key_present or public_present) and not (signing_key.is_file() and public_key.is_file()):
        raise ValueError(f"Expected both private and public signing keys at {signing_key} and {public_key}.")
    if public_present:
        public_key_identity(public_key.read_text())
    for tool in ("git", "gh", "ssh-keygen", "bazelisk"):
        if not shutil.which(tool):
            raise ValueError(f"Install {tool} before running setup.")
    version = re.search(r"(\d+)\.(\d+)", run("git", "version", capture=True))
    if not version or tuple(map(int, version.groups())) < (2, 34):
        raise ValueError("Git 2.34 or newer is required for SSH commit signing.")

    authenticate()
    username = run("gh", "api", "--hostname", "github.com", "user", "--jq", ".login", capture=True)
    verified_emails = run(
        "gh", "api", "--hostname", "github.com", "user/emails", "--jq", ".[] | select(.verified) | .email", capture=True
    )
    if email not in verified_emails.splitlines():
        raise ValueError(f"Verify {email} on your GitHub account before running setup.")

    if not key_present:
        signing_key.parent.mkdir(parents=True, exist_ok=True)
        run("ssh-keygen", "-t", "ed25519", "-C", email, "-f", str(signing_key))
    identity = public_key_identity(public_key.read_text())
    registered_keys = run(
        "gh", "api", "--hostname", "github.com", "user/ssh_signing_keys", "--paginate", "--jq", ".[].key", capture=True
    )
    if not any(key.split()[:2] == identity for key in registered_keys.splitlines()):
        run("gh", "ssh-key", "add", str(public_key), "--type", "signing", "--title", "NRO commit signing")

    run("gh", "repo", "fork", REPOSITORY, "--clone=false")
    run(
        "git",
        "-c",
        f"{CREDENTIAL_HELPER}=",
        "-c",
        f"{CREDENTIAL_HELPER}=!gh auth git-credential",
        "clone",
        f"https://github.com/{username}/remediation-orchestrator.git",
        str(destination),
    )
    run("git", "config", "--local", "--replace-all", CREDENTIAL_HELPER, "", cwd=destination)
    run("git", "config", "--local", "--add", CREDENTIAL_HELPER, "!gh auth git-credential", cwd=destination)
    # Builds that fetch this repository as a dependency run Git outside the checkout.
    run("gh", "auth", "setup-git", "--hostname", "github.com", cwd=destination)
    run("git", "remote", "add", "upstream", f"https://github.com/{REPOSITORY}.git", cwd=destination)
    run("gh", "repo", "set-default", REPOSITORY, cwd=destination)
    settings = {
        "user.name": name,
        "user.email": email,
        "gpg.format": "ssh",
        "user.signingkey": str(signing_key),
        "commit.gpgsign": "true",
        "push.default": "current",
        "alias.ci": "commit -s",
        "alias.ca": "commit --amend -s",
    }
    for setting, value in settings.items():
        run("git", "config", "--local", setting, value, cwd=destination)
    run("git", "fetch", "upstream", cwd=destination)
    run("git", "switch", "-c", "my-change", "upstream/main", cwd=destination)
    run("bazelisk", "build", "//cmd/maestro", cwd=destination)
    print(f"\nReady: {destination}\nUse git ci to commit with a DCO sign-off and cryptographic signature.")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", help="new checkout directory")
    parser.add_argument("--name", default=os.environ.get("NRO_NAME", ""), help="commit author name (or NRO_NAME)")
    parser.add_argument("--email", default=os.environ.get("NRO_EMAIL", ""), help="verified GitHub email (or NRO_EMAIL)")
    parser.add_argument(
        "--signing-key",
        default=os.environ.get("NRO_SIGNING_KEY", "~/.ssh/nro_signing"),
        help="private SSH signing key (default: ~/.ssh/nro_signing, or NRO_SIGNING_KEY)",
    )
    args = parser.parse_args(argv)
    try:
        dev_setup(args.destination, args.name, args.email, args.signing_key)
    except subprocess.CalledProcessError as error:
        print(f"Command failed: {error.cmd} (exit {error.returncode})", file=sys.stderr)
        return error.returncode if error.returncode > 0 else 128 - error.returncode
    except (ValueError, OSError) as error:
        print(error, file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        return 130
    return 0


if __name__ == "__main__":
    sys.exit(main())
