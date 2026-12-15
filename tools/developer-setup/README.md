# GitHub developer setup

Set up a public fork with SSH commit signing and DCO aliases.
Fresh checkouts also build the service. Complete browser authorization when
requested, then enter a signing-key passphrase if creating a key.

Install the latest Python 3, Git, GitHub CLI, and Bazelisk. On macOS:

```sh
brew install python git gh bazelisk
```

Enable GitHub 2FA and complete any required organization SSO authorization.
NVIDIA contributors need membership in `dsx-ai-factory` for automatic CI on
trusted PRs. Use an email verified on your GitHub account.

## Start from the public repository

Run the script from an up-to-date checkout of the public project. If you need
a copy, run these commands in your projects directory with a new name for
`ro-setup`:

```sh
git clone --depth 1 --branch main https://github.com/dsx-ai-factory/remediation-orchestrator.git ro-setup
cd ro-setup
```

For a fresh working checkout, choose a destination that does not exist:

```sh
python3 tools/developer-setup/dev_setup.py \
  "$HOME/projects/remediation-orchestrator-work" \
  --name "Your Name" --email "you@example.com"
```

Setup creates or reuses a public fork owned by your active GitHub account.
It verifies the fork's owner, visibility, and direct parent before using it.
Setup pushes nothing. To use a different repository name, add
`--fork-name remediation-orchestrator-public`. If you already have a public
fork under another name, pass its actual name. If GitHub is still creating
the fork, wait for it to become available and rerun. If a clone was
interrupted, inspect that directory and choose a new destination for a fresh
clone. [GitHub fork API](https://docs.github.com/en/rest/repos/forks#create-a-fork)

## When your fork name is already taken

Keep your existing repository and give the public fork a different name.
This also works for contributors whose private fork was detached when upstream
became public. The old repository stays private, with its branches and history.
[GitHub fork visibility](https://docs.github.com/en/pull-requests/reference/forks)

For a clean start, add `--fork-name remediation-orchestrator-public` to the
fresh-checkout command above. Your old checkout keeps its remotes and any
uncommitted work. In the new checkout, `origin` points to your public fork.

To keep using an existing checkout, first inspect `git status --short --branch`,
`git branch -vv`, `git stash list`, and `git remote -v` there. If the only
remote is your old private origin, confirm that you have the right checkout
and add `upstream` there:

```sh
git remote add upstream https://github.com/dsx-ai-factory/remediation-orchestrator.git
```

From the public setup-script directory, pass the path to your old checkout:

```sh
python3 tools/developer-setup/dev_setup.py "$HOME/projects/my-existing-checkout" \
  --existing --fork-name remediation-orchestrator-public \
  --name "Your Name" --email "you@example.com"
```

Existing mode configures signing and adds or verifies the `public-fork`
remote. It keeps your current branch, tracking settings, stashes, and working
files in place. Rerun the same command to verify the existing public remote.
If setup reports a conflict, inspect the remote URLs or choose a fresh checkout.

### Optional: reuse the original GitHub name

Choose this path before creating a differently named public fork. GitHub
allows one personal fork per repository network.

GitHub stops redirecting the old repository URL after you reuse its name.
An old clone could then push private commits to the new public fork.
Complete the following steps **before creating a public fork at the old URL**.
[GitHub repository renames](https://docs.github.com/en/repositories/creating-and-managing-repositories/renaming-a-repository)

1. Rename the private repository in GitHub settings, keeping its visibility
   private. Verify the renamed repository, substituting your account and name:
   `gh api --hostname github.com repos/YOUR_USERNAME/RENAMED_PRIVATE_REPO --jq '[.full_name, .visibility]'`.
2. In **every** clone that uses the old URL, run `git remote -v`. For each
   affected remote inspect `git remote get-url --all REMOTE` and
   `git remote get-url --push --all REMOTE`. For a typical single-URL
   `origin`, update it as follows. If it also has an explicit push URL,
   update that URL with the second command.

   ```sh
   git remote set-url origin git@github.com:YOUR_USERNAME/RENAMED_PRIVATE_REPO.git
   git remote set-url --push origin git@github.com:YOUR_USERNAME/RENAMED_PRIVATE_REPO.git
   ```

3. Repeat both `get-url` checks for each affected remote. With multiple URLs
   or Git URL rewrites, update each entry that resolves to the old name.
   Check CI, scripts, and collaborators' clones for hard-coded push targets.
   If you cannot account for every writer, keep the names distinct.
4. Once every private writer uses the renamed repository, open the public
   upstream project on GitHub, select **Fork**, and create the public fork
   under the original name in your account. Rerun setup with that name to
   verify and use the fork.

### Port selected work and check the proposed PR

A fresh setup creates `my-change` from public `upstream/main`. For existing
mode, run these commands **in your old checkout**. Use an unused branch and
directory name. The separate worktree leaves staged, unstaged, and untracked
files in place.

```sh
git fetch upstream main:refs/remotes/upstream/main
git worktree add --no-track -b my-public-change ../ro-public-change upstream/main
cd ../ro-public-change
```

Inspect each old commit with `git show OLD_SHA`. In a shared repository, use
`git cherry-pick --no-commit OLD_SHA` for a commit whose entire change is
intended. To take only specific files, or to transfer work into a fresh clone,
apply a path-limited patch in the public worktree:

```sh
git -C /path/to/old/checkout diff --binary OLD_SHA^ OLD_SHA -- path/to/file | git apply --index
```

For uncommitted tracked changes, use `diff --binary HEAD -- path/to/file`
on the left side. Copy intended untracked files individually and stage each with
`git add -- path/to/file`. Inspect `git diff --cached` and use `git ci` to create a signed, DCO-signed-off commit.
Repeat for each selected change. Before publishing, check **every** outgoing
commit, including messages and files later deleted, and the final PR diff:

```sh
git log --format=fuller -p upstream/main..HEAD
git diff --stat upstream/main...HEAD
git diff upstream/main...HEAD
```

If there is an earlier PR, check its state and head branch before opening
another. A merged PR needs no replacement. Continue an open PR if it already
tracks the intended public branch. For a replacement, carry forward outstanding
feedback and cross-reference the public PRs.

When the outgoing commits and files match your selection, follow the publishing
steps below. Use `public-fork` for existing mode and `origin` for a fresh clone.

## Signing and opening a PR

The default signing key is `~/.ssh/nro_signing`. Existing keys are reused, and
keys already registered with GitHub are not uploaded again. To use another key:

```sh
python3 tools/developer-setup/dev_setup.py \
  "$HOME/projects/remediation-orchestrator-work" \
  --name "Your Name" --email "you@example.com" \
  --signing-key "$HOME/.ssh/id_ed25519"
```

The private signing key stays on your machine. Only its public key is uploaded.

The script uses your active GitHub account. It signs in only when no account is
configured and uses `gh auth refresh` to add missing permissions while retaining
existing scopes. This includes `workflow` so you can push GitHub Actions changes.
Your GitHub CLI protocol preference is preserved.

Git identity, signing, aliases, and the HTTPS credential helper are configured
in the selected checkout. The clone uses the same helper for that command. The
script also runs `gh auth setup-git --hostname github.com`, so Git outside the
checkout, such as a build that fetches this repository as a dependency, uses
GitHub CLI credentials too. This replaces any other Git credential helper you
have for github.com.
GitHub CLI stores authentication for your account.

If you use `GH_TOKEN` or `GITHUB_TOKEN`, the token must already grant the required
scopes. To use credentials stored by GitHub CLI instead:

```sh
unset GH_TOKEN GITHUB_TOKEN
```

For a fresh checkout, make your change on `my-change`, run the relevant tests
and formatter, stage the selected files, and commit with `git ci`.

From the reviewed feature branch, check that every push URL shown is your
verified public fork. Choose the remote for your checkout:

```sh
remote=YOUR_PUBLIC_REMOTE  # replace with origin (fresh) or public-fork (--existing)
branch=$(git branch --show-current)
git remote get-url --push --all "$remote"
```

Publish that branch and open the draft PR against the public project's `main`:

```sh
git -c push.followTags=false push --recurse-submodules=no "$remote" "HEAD:refs/heads/$branch"
gh pr create --repo dsx-ai-factory/remediation-orchestrator \
  --base main --head "$(gh api --hostname github.com user --jq .login):$branch" --draft
```

Open the returned PR URL and check its base, head, **Commits**, and
**Files changed** against your local review. For the same check from the CLI:

```sh
gh pr view PR_URL --json baseRefName,headRepository,headRepositoryOwner,headRefName,commits,files
```

`git ci` adds the DCO sign-off. The checkout signs commits automatically.
Ready PRs with trusted authors and verified signatures run CI automatically.
For a trusted draft PR, an organization member can comment `/ok to test`.
See [CONTRIBUTING.md](../../CONTRIBUTING.md) for the full review and CI process.

## Tests

Run from the repository root:

```sh
bazelisk test //tools/developer-setup:dev_setup_test
```

The tests use isolated local Git repositories and simulate GitHub responses.
They exercise fork setup, migration, and reruns, and compare the proposed PR
against upstream `main`. GitHub login and signature verification require a
manual check with a real account.
