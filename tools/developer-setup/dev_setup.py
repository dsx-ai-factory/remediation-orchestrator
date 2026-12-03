#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Set up a public GitHub fork and a checkout with signed commits."""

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


def run(*command, cwd=None, capture=False, env=None, capture_stderr=False):
    """Keep interactive prompts attached to the terminal and stop on failure."""
    result = subprocess.run(
        list(command),
        cwd=cwd,
        env={**os.environ, **(env or {}), "GH_HOST": "github.com"},
        check=True,
        text=True,
        stdout=subprocess.PIPE if capture else None,
        stderr=subprocess.PIPE if capture_stderr else None,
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


def lookup_repository(full_name):
    try:
        response = run(
            "gh",
            "api",
            "--hostname",
            "github.com",
            f"repos/{full_name}",
            "--include",
            capture=True,
            capture_stderr=True,
        )
    except subprocess.CalledProcessError as error:
        # gh api exits nonzero for every HTTP failure. Only a 404 permits creation.
        if re.match(r"HTTP/\S+ 404\b", error.stdout or ""):
            return None
        if error.stderr:
            print(error.stderr.strip(), file=sys.stderr)
        raise
    _, _, body = response.partition("\n\n")
    return json.loads(body)


def verify_fork(repo, full_name):
    if (
        repo.get("visibility") != "public"
        or repo.get("fork") is not True
        or repo.get("full_name", "").lower() != full_name.lower()
        or (repo.get("parent") or {}).get("full_name", "").lower() != REPOSITORY.lower()
    ):
        raise ValueError(
            f"{full_name} must be a public fork of {REPOSITORY}. Keep your existing repository "
            "and retry with --fork-name and a different name, such as remediation-orchestrator-public."
        )
    return repo["full_name"]


def public_fork(username, fork_name):
    requested = f"{username}/{fork_name or REPOSITORY.split('/')[1]}"
    repo = lookup_repository(requested)
    if repo is not None:
        if repo.get("full_name", "").lower() != requested.lower():
            raise ValueError(
                f"{requested} resolves to a different repository. Choose another --fork-name, or follow the "
                "developer setup guide before reusing a renamed repository's old name."
            )
        return verify_fork(repo, requested)

    # Fork creation can be asynchronous. Check the actual repository GitHub selects.
    command = [
        "gh",
        "api",
        "--hostname",
        "github.com",
        f"repos/{REPOSITORY}/forks",
        "--method",
        "POST",
        "-F",
        "default_branch_only=true",
        "--jq",
        ".full_name",
    ]
    if fork_name:
        command.extend(["-f", f"name={fork_name}"])
    try:
        full_name = run(*command, capture=True)
    except subprocess.CalledProcessError:
        print(
            "If the repository name is occupied, retry with --fork-name and an unused name or your existing public fork's name.",
            file=sys.stderr,
        )
        raise
    owner, _, name = full_name.partition("/")
    if owner.lower() != username.lower() or not re.fullmatch(r"[A-Za-z0-9_.-]+", name) or name in {".", ".."}:
        raise ValueError("GitHub returned an unexpected fork owner or name.")
    if fork_name and name.lower() != fork_name.lower():
        raise ValueError(f"GitHub returned {full_name}. Check your existing fork and retry with its name.")
    repo = lookup_repository(full_name)
    if repo is None:
        raise ValueError(f"GitHub is preparing {full_name}. Wait for it to open on GitHub, then rerun setup.")
    return verify_fork(repo, full_name)


def remote_matches(destination, remote, repository, push=False):
    options = ["--push"] if push else []
    urls = run("git", "remote", "get-url", "--all", *options, remote, cwd=destination, capture=True)
    expected = {
        f"https://github.com/{repository}",
        f"git@github.com:{repository}",
        f"ssh://git@github.com/{repository}",
    }
    return len(urls.splitlines()) == 1 and urls.lower().removesuffix(".git") in {url.lower() for url in expected}


def verify_fork_remote(destination, remote, fork):
    if not remote_matches(destination, remote, fork) or not remote_matches(destination, remote, fork, push=True):
        raise ValueError(f"The effective fetch or push URL for {remote} points elsewhere. Check git remote -v.")


def verify_upstream(destination):
    if not remote_matches(destination, "upstream", REPOSITORY):
        raise ValueError(f"The effective fetch URL for upstream must point to {REPOSITORY}. Check git remote -v.")


def existing_remotes(destination):
    root = run("git", "rev-parse", "--show-toplevel", cwd=destination, capture=True)
    if Path(root).resolve() != destination.resolve():
        raise ValueError("Use the root directory of the existing Git checkout.")
    return set(run("git", "remote", cwd=destination, capture=True).splitlines())


def dev_setup(destination, name, email, signing_key, fork_name=None, existing=False):
    destination = Path(destination).expanduser().absolute()
    signing_key = Path(signing_key).expanduser().absolute()
    public_key = Path(f"{signing_key}.pub")
    if not name.strip() or not email.strip():
        raise ValueError("Provide a name and an email verified on your GitHub account.")
    if fork_name is not None and (not re.fullmatch(r"[A-Za-z0-9_.-]+", fork_name) or fork_name in {".", ".."}):
        raise ValueError("Provide a repository name without an owner or URL for --fork-name.")
    if existing:
        if not destination.is_dir() or destination.is_symlink():
            raise ValueError("Use an existing checkout directory with --existing.")
    elif destination.exists() or destination.is_symlink():
        raise ValueError(f"Checkout already exists: {destination}. Choose a new directory.")
    key_present = signing_key.exists() or signing_key.is_symlink()
    public_present = public_key.exists() or public_key.is_symlink()
    if (key_present or public_present) and not (signing_key.is_file() and public_key.is_file()):
        raise ValueError(f"Expected both private and public signing keys at {signing_key} and {public_key}.")
    if public_present:
        public_key_identity(public_key.read_text())
    required_tools = ["git", "gh", "ssh-keygen"]
    if not existing:
        required_tools.append("bazelisk")
    for tool in required_tools:
        if not shutil.which(tool):
            raise ValueError(f"Install {tool} before running setup.")
    version = re.search(r"(\d+)\.(\d+)", run("git", "version", capture=True))
    if not version or tuple(map(int, version.groups())) < (2, 34):
        raise ValueError("Git 2.34 or newer is required for SSH commit signing.")

    remotes = existing_remotes(destination) if existing else set()
    if "upstream" in remotes:
        verify_upstream(destination)

    authenticate()
    username = run("gh", "api", "--hostname", "github.com", "user", "--jq", ".login", capture=True)
    verified_emails = run(
        "gh", "api", "--hostname", "github.com", "user/emails", "--jq", ".[] | select(.verified) | .email", capture=True
    )
    if email not in verified_emails.splitlines():
        raise ValueError(f"Verify {email} on your GitHub account before running setup.")

    fork = public_fork(username, fork_name)
    if existing:
        if "upstream" not in remotes and not (
            "origin" in remotes
            and (remote_matches(destination, "origin", REPOSITORY) or remote_matches(destination, "origin", fork))
        ):
            raise ValueError(f"Confirm this checkout belongs to {REPOSITORY} and add its upstream remote first.")
        if "public-fork" in remotes:
            verify_fork_remote(destination, "public-fork", fork)

    if not key_present:
        signing_key.parent.mkdir(parents=True, exist_ok=True)
        run("ssh-keygen", "-t", "ed25519", "-C", email, "-f", str(signing_key))
    identity = public_key_identity(public_key.read_text())
    registered_keys = run(
        "gh", "api", "--hostname", "github.com", "user/ssh_signing_keys", "--paginate", "--jq", ".[].key", capture=True
    )
    if not any(key.split()[:2] == identity for key in registered_keys.splitlines()):
        run("gh", "ssh-key", "add", str(public_key), "--type", "signing", "--title", "NRO commit signing")

    fork_url = f"https://github.com/{fork}.git"
    if existing:
        if "public-fork" not in remotes:
            run("git", "remote", "add", "public-fork", fork_url, cwd=destination)
    else:
        run(
            "git",
            "-c",
            f"{CREDENTIAL_HELPER}=",
            "-c",
            f"{CREDENTIAL_HELPER}=!gh auth git-credential",
            "clone",
            fork_url,
            str(destination),
        )
    fork_remote = "public-fork" if existing else "origin"
    if fork_remote not in remotes:
        verify_fork_remote(destination, fork_remote, fork)
    run("git", "config", "--local", "--replace-all", CREDENTIAL_HELPER, "", cwd=destination)
    run("git", "config", "--local", "--add", CREDENTIAL_HELPER, "!gh auth git-credential", cwd=destination)
    # Builds that fetch this repository as a dependency run Git outside the checkout.
    run("gh", "auth", "setup-git", "--hostname", "github.com", cwd=destination)
    if "upstream" not in remotes:
        run("git", "remote", "add", "upstream", f"https://github.com/{REPOSITORY}.git", cwd=destination)
        verify_upstream(destination)
    run("gh", "repo", "set-default", REPOSITORY, cwd=destination)
    settings = {
        "user.name": name,
        "user.email": email,
        "gpg.format": "ssh",
        "user.signingkey": str(signing_key),
        "commit.gpgsign": "true",
        "alias.ci": "commit -s",
        "alias.ca": "commit --amend -s",
    }
    if not existing:
        settings["push.default"] = "current"
    for setting, value in settings.items():
        run("git", "config", "--local", setting, value, cwd=destination)
    if existing:
        print(f"Public fork: {fork} (remote public-fork). Review the migration guide before pushing.")
    else:
        run("git", "fetch", "upstream", cwd=destination)
        run("git", "switch", "--no-track", "-c", "my-change", "upstream/main", cwd=destination)
        run("bazelisk", "build", "//cmd/maestro", cwd=destination)
    print(f"\nReady: {destination}\nUse git ci to commit with a DCO sign-off and cryptographic signature.")


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", help="checkout directory")
    parser.add_argument(
        "--existing", action="store_true", help="configure an existing checkout and keep its current branch"
    )
    parser.add_argument(
        "--fork-name", help="repository name for your public fork (for example, remediation-orchestrator-public)"
    )
    parser.add_argument("--name", default=os.environ.get("NRO_NAME", ""), help="commit author name (or NRO_NAME)")
    parser.add_argument("--email", default=os.environ.get("NRO_EMAIL", ""), help="verified GitHub email (or NRO_EMAIL)")
    parser.add_argument(
        "--signing-key",
        default=os.environ.get("NRO_SIGNING_KEY", "~/.ssh/nro_signing"),
        help="private SSH signing key (default: ~/.ssh/nro_signing, or NRO_SIGNING_KEY)",
    )
    args = parser.parse_args(argv)
    try:
        dev_setup(args.destination, args.name, args.email, args.signing_key, args.fork_name, args.existing)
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
