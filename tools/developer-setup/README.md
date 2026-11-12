# GitHub developer setup

Create a fork and a fresh checkout with SSH commit signing and DCO aliases.
The script builds the service after setup. Complete browser authorization when
requested, then enter a signing-key passphrase if creating a key.

Install the latest Python 3, Git, GitHub CLI, and Bazelisk. On macOS:

```sh
brew install python git gh bazelisk
```

Enable GitHub 2FA and complete any required organization SSO authorization.
NVIDIA contributors need membership in `dsx-ai-factory` for automatic CI on
trusted PRs. Use an email verified on your GitHub account.

Run from the root of your Remediation Orchestrator checkout:

```sh
python3 tools/developer-setup/dev_setup.py \
  "$HOME/projects/remediation-orchestrator-work" \
  --name "Your Name" --email "you@example.com"
```

Choose a destination that does not exist. The script leaves existing checkouts
alone. If setup fails after cloning, inspect the new checkout before removing it
or choosing another destination for a retry.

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
in the new checkout. The clone uses the same helper for that command. The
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

Make your change on the new `my-change` branch, then:

```sh
cd "$HOME/projects/remediation-orchestrator-work"

# Run the tests for the code you changed.
bazelisk run //tools/format

git add <changed-files>
git ci -m "fix: describe the change"
git push -u origin HEAD

gh pr create --repo dsx-ai-factory/remediation-orchestrator \
  --base main \
  --head "$(gh api --hostname github.com user --jq .login):$(git branch --show-current)" \
  --draft
```

`git ci` adds the DCO sign-off. The checkout signs commits automatically.

## Verify your first pull request

Check that GitHub marks your commit as **Verified** and that its message
includes a `Signed-off-by` trailer.

Ready PRs with trusted authors and verified signatures run CI automatically.
For a trusted draft PR, an organization member, including the author, can
comment `/ok to test` to start CI. Marking the PR ready for review also starts
CI automatically.

Check the original PR for CI results. Push subsequent changes to your fork;
the bot updates its upstream copy. Do not edit the bot-managed
`pull-request/<number>` branch.

See [CONTRIBUTING.md](../../CONTRIBUTING.md) for the full review and CI process,
including approval requirements for untrusted contributions.

## Tests

Run from the repository root:

```sh
bazelisk test //tools/developer-setup:dev_setup_test
```

CI includes this test target. Tests mock
subprocess calls and use an isolated home directory with no inherited
credentials. They do not log in, create real keys, fork repositories, or build
the service. Authentication and GitHub signature verification still need a
manual end-to-end check.