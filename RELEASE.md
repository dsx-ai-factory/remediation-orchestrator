# Release Policy

This document describes how NVIDIA Remediation Orchestrator (NRO) is branched,
versioned, tested, published, and supported. The release manager coordinates QA,
reviews the candidate's check results, and publishes the approved revision.

## Experimental project and module lifecycle

NRO is Experimental and intended for evaluation. Interfaces, configuration,
and behavior may change incompatibly. This policy does not publish a release
or change earlier releases' terms.

The [module catalog](MODULES.md) lists each module and named family with its
lifecycle. Modules inherit Experimental unless they declare an override.
Experimental modules can change incompatibly. Stable modules are recommended
by maintainers under their documented conditions and guarantees. Deprecated
modules explain why they are deprecated and whether removal is scheduled.
They may remain as references for future replacements. Prerequisites describe
required external services, tools, credentials, and access.

A stable release tag records QA approval through the process below. It does
not promote Experimental modules to Stable or establish an SLA. The
maintenance window in this document identifies which release series receives
selected fixes. Read module prerequisites and release-specific compatibility
and migration notes before upgrading.

Every release's notes must state the project lifecycle and identify lifecycle
changes, breaking changes, migrations, and unavailable prerequisites relevant
to that release. The release workflow adds the project notice and module catalog
link to the reviewed version-specific notes. Maintainers review release-specific
lifecycle, compatibility, and migration information before approving the selected
candidate for promotion.

## TL;DR

- Deploy the latest stable `vX.Y.Z` tag from the current minor release series.
- Use `main` for ongoing development and `vX.Y.Z-rc.N` tags for candidate testing.
- Maintainers sign and push RC tags. **Release** verifies each tag before
  starting candidate checks.
- QA approval happens outside GitHub. Only manual promotion publishes a release.
- Each patch version has its own branch. Published tags and branches stay fixed.
- Only the current minor series receives patches. Publishing a new minor release
  ends support for the previous series.

## Branches

A branch is an evolving line of work; a tag names a fixed commit. The `-rc.N`
suffix belongs to the tag, never to the branch name.

| Branch | Purpose |
| --- | --- |
| `main` | Reviewed development for future releases. |
| `release/X.Y.Z` | Fixes and QA for one specific release version. |

### Main Branch

Keep `main` releasable through normal review and CI. A passing commit on `main`
is not an externally approved release. Feature work belongs here; maintainers
or agents select the fixes that also need to reach a release branch.

### Release Branches

**Release** creates `release/X.Y.Z` at a verified `vX.Y.Z-rc.1` commit on `main`
when the branch is missing. All candidates for that version share the branch
while QA and fixes advance it. Once the stable tag is created, leave the branch
unchanged, even if GitHub release publication still needs to be retried.

Patch versions use separate branches. For example, `release/0.11.0` and
`release/0.11.1` each have their own candidate cycle and final tag. Create a
maintenance-patch branch from the previous stable tag before applying its fixes.

### Tag Naming

Versions use `vX.Y.Z`: `X` is the major version, `Y` the minor version, and `Z`
the patch version. The candidate number `N` starts at 1 for each version.

- **`vX.Y.Z-rc.N`** identifies a release candidate, such as `v0.11.0-rc.2`.
  RC tags start candidate checks; they do not publish GitHub prereleases.
- **`vX.Y.Z`** identifies a stable release, such as `v0.11.0` or `v0.11.1`.
  Manual promotion creates this tag at the approved candidate's exact commit
  and publishes its GitHub release.

Never move or reuse a release tag for a different commit.

## Release Cadence

[Governance](GOVERNANCE.md#releases) sets a planning target of at least one minor
release per quarter. Patch releases ship as fixes warrant them; security releases
ship after coordinated disclosure and validation. These are planning guidelines,
not a fixed QA duration or delivery SLA.

Record the source revision, configuration, and scope for each validation run.

Minor releases undergo QA of the application as a whole. Patch-release QA focuses
on the fix and affected behavior, with scope based on severity and risk. Every
published release goes through external approval.

### Minor Releases

1. Select a reviewed commit on `main` that contains the release workflows and
   confirm its CI results.
2. Sign and push tag `vX.Y.0-rc.1` at that commit. **Release** creates branch
   `release/X.Y.0` and starts candidate checks.
3. QA tests that tagged revision. Apply selected fixes to the release branch and
   sign and push the next RC tag for each revision selected for QA.
4. Manually promote the approved RC to stable tag `vX.Y.0` and its GitHub release.

### Patch Releases

Start each patch from the previous stable tag in the supported minor series. For
example, after `v0.11.0`:

1. Create branch `release/0.11.1` from tag `v0.11.0`.
2. Apply the selected fixes, normally through reviewed PRs with passing CI.
3. Sign and push tag `v0.11.1-rc.1` at the resulting commit. **Release** starts
   checks for that candidate.
4. Complete QA and manually promote an approved RC to `v0.11.1`.

A new branch created automatically from an initial RC must start at a commit on
`main`. Creating a maintenance branch first allows it to carry selected fixes
from the previous stable revision instead.

### Sign and Push an RC Tag

Maintainers or agents manage cherry-picks and release-branch changes. Merge changes
into `main` first where applicable. These workflows do not open backport PRs.
Maintainers decide which changes belong in the release, including features and
breaking changes, and review compatibility and migration needs before promotion.

Maintainers with upstream tag creation access use a signing key registered with
GitHub. See [Signing tags](https://docs.github.com/en/authentication/managing-commit-signature-verification/signing-tags)
for key setup. Use the next sequential RC number and the release-branch commit
selected for QA. Candidate checks require the preceding RC to point to that
commit or one of its ancestors.

This example tags the tip of `release/0.11.0` as the second candidate. Verify the
signature locally before pushing. For SSH signing, `git verify-tag` reads trusted
public keys from the file configured in `gpg.ssh.allowedSignersFile`.

```sh
git fetch upstream &&
  git tag -s -m "Release candidate v0.11.0-rc.2" v0.11.0-rc.2 upstream/release/0.11.0 &&
  git verify-tag v0.11.0-rc.2 &&
  git push upstream refs/tags/v0.11.0-rc.2
```

### Candidate Checks

After validating the RC, **Release** starts **CI**, **Helm**, **MiniSlurm**,
**Dependency license check**, **Apache license headers**, **Secret Scan (Pulse)**, and **CodeQL**
against its tag. Together these run the build, tests, Gazelle/tidy, license
checks, secret scan, and CodeQL analysis on the candidate revision.

Follow the individual runs in Actions. Success of the dispatching job means the
checks were started, not that they passed. Review outstanding security findings;
a successful or skipped scan does not establish that there are no findings.
Checks do not replace QA, and no candidate run publishes a GitHub release.

### Preparing release notes

Every stable release requires `release-notes/vX.Y.Z.md` in the selected
candidate. For example, `v0.12.0-rc.2` publishes `release-notes/v0.12.0.md`.
Notes may be drafted and reviewed in any tool; publication reads only the
committed Markdown file.

1. Copy the finished draft into the version's file. Summarize user-visible
   changes and any upgrade actions, prerequisites, or known limitations that
   apply. Use absolute links so references work on the GitHub release page.
2. Submit the file through the normal reviewed PR process, before the first RC
   or during release-branch stabilization. Keep earlier versions' files unchanged.
3. Select an RC that contains the final notes and obtain approval for that
   revision and its notes.
4. Run **Release** with that RC tag and `promote=true`, as described below.

Use whatever Markdown headings suit the release. Omit `Project lifecycle` and
`Promotion`: the workflow adds those sections before the reviewed text. Put
one-time context in the notes itself; for `v0.12.0`, explain that this is the first
public release and continues the earlier private version sequence. Maintainers
review Markdown content and rendering; the script does not parse it.

Candidate checks validate the file when present, before starting the other CI
workflows. A missing file is allowed during stabilization, but promotion requires
a nonempty regular file. There is no fallback to generated notes. The complete
release body must fit the publication action's 124999 UTF-16 code-unit limit;
oversized bodies fail before stable-tag creation.

Later edits on `main` or a newer release-branch tip do not change the selected
RC's notes. Before the stable tag is created, revise them by committing the edit
and approving a new RC. Once that tag exists, follow
[Retry and Recovery](#retry-and-recovery); never move an existing tag.

### Final Publication

Run **Release** from the default branch with `tag=vX.Y.Z-rc.N` and `promote=true`.
This manual action records that approval was obtained outside GitHub. There is
no GitHub approval gate or designated approver list.

The selected RC must belong to the matching release branch; it need not be the
latest RC. The workflow records its SHA before entering the release queue and
rejects a moved tag or an already published version. It creates stable tag
`vX.Y.Z` at that exact SHA, never at an implicitly selected branch tip.

The GitHub release contains source archives, a CycloneDX source dependency SBOM,
and the selected version's notes. The workflow reads the notes from the approved
source SHA and prepares the complete body before creating the stable tag.
Trusted workflow helpers come from the default branch. The body includes an
Experimental project notice and a Promotion section recording the approved RC
tag, source SHA, and promotion-run URL. See
[SECURITY.md](SECURITY.md#release-dependency-sbom) for the SBOM's coverage.

SBOM generation uses an archive of the approved commit and must succeed before
the stable tag is created. The release remains a draft until the SBOM upload
succeeds. If upload or publication fails, rerun the workflow with the same RC
to finish publishing the draft. Retries read the notes from the same approved
revision and replace the draft body without appending duplicate sections. The
promotion-run URL identifies the attempt that publishes the release.

The candidate must contain a regular `MODULES.md` file before a new stable tag
is created. When retrying an older tag without that file, the catalog link uses
the trusted workflow helper revision; it describes that revision rather than
the older release.

## Which Version Should I Use?

| Goal | Revision |
| --- | --- |
| Deploy a supported release | Latest stable tag in the current minor series. |
| Test a candidate with QA | The specific RC tag selected for that QA cycle. |
| Develop or evaluate unreleased changes | A reviewed commit on `main`. |

Use the source revision named by the tag when reproducing a release issue.
A branch tip can advance during QA and may differ from the tested candidate.

## Support Policy

NRO supports the latest stable minor series (`X.Y`) through its latest patch
(`Z`). Selected bug and security fixes ship as new patch releases in that series.
New features ship in a future minor release.

When a new minor release is published, the previous series becomes end-of-life
(EOL) and receives no further patches. For example, `v0.12.0` ends support for
`v0.11.*`. There is no separate long-term maintenance tier; users of an older
minor series should upgrade to the current series to receive fixes.

Support applies to the minor series, not to an indefinitely maintained branch.
A published `release/X.Y.Z` branch stays fixed; supported fixes go into the next
patch version's branch and candidate cycle.

## Backward Compatibility

Follow [Governance](GOVERNANCE.md#releases) for versioning and migration guidance.
Release notes identify breaking changes and explain migration when behavior or
public interfaces change incompatibly. Maintainers review feature
and breaking changes during release-branch stabilization; candidate automation
does not infer compatibility from commit titles.

[Deprecated public interfaces](GOVERNANCE.md#deprecation-and-project-retirement)
receive migration guidance. State the removal release when one is scheduled.
Otherwise, state that no removal release is scheduled. Preserve the
interfaces needed to replay recorded workflow histories. When practical, removal
waits for the next major version.

## Maintainer Operations

### Repository Setup

Activate this process after the upstream source-authority handoff. The generated
distribution remains governed by its existing contribution policy. Apache source
preparation does not announce public availability. Earlier evaluation-only
releases must continue from pre-conversion revisions with their original terms.

- Enable GitHub Actions and allow the actions referenced by the release and CI
  workflows. Automation uses the built-in `GITHUB_TOKEN`; no additional release
  token is required. Existing CI credentials are still needed.
- Protect `main` and `release/**` with reviews and existing CI checks. Allow
  release-branch creation before checks have run on the new branch.
- Protect release tags against updates/deletions. Creation rules must allow
  maintainers to push RC tags and workflows to create release branches and tags.

Candidate checks use explicit dispatches with `actions: write`, rather than
relying on workflow-created branch or tag pushes to trigger another workflow.

### Private image and chart publication

**Publish image and charts** runs on each push to `main`. For signed RC tags,
including backports, **Release** dispatches it on `main` with the exact tag
and SHA. The publisher verifies the RC signature again on manual retries.
Promotion dispatches it after the stable GitHub release
is published. Each dispatch starts a separate run. Check that run for the
result before consuming any of the five artifacts. Candidate checks and
QA proceed independently.

| Source | Image and chart version |
| --- | --- |
| Push to `main` | `0.0.0-main.g<full-commit-sha>` |
| `vX.Y.Z-rc.N` | `X.Y.Z-rc.N` |
| `vX.Y.Z` | `X.Y.Z` |

The `0.0.0` release sandbox is excluded. From the selected revision the
workflow builds `//:flat_registry_bundle` and
`//:relay_agent_flat_registry_bundle` in the same isolated source checkout and
Bazel invocation, with the same selected version and source SHA. Older release branches
must include the packaging changes before cutting a new candidate. Leave
published tags fixed. The original `//:charts_with_image_bundle` and source
chart keep their existing names. The existing
`//:relay_agent_chart_with_image_bundle` and relay source chart also retain their
names for consumers using separate image and chart prefixes.

All repositories sit directly below the configured private prefix.

| Repository | Contents |
| --- | --- |
| `remediation-orchestrator-image` | Linux amd64 and arm64 image index |
| `remediation-orchestrator-chart` | Server chart |
| `remediation-orchestrator-bootstrap` | Bootstrap chart |
| `remediation-orchestrator-relay-agent` | Linux amd64 and arm64 relay agent image index |
| `remediation-orchestrator-relay-agent-chart` | Relay agent chart |

Use explicit versions. Keep the same Helm release name, namespace and naming
overrides during upgrades. The server package name and `helm.sh/chart` label
change. The default resource names and selectors stay the same. Update chart
dependencies and any rules matching the package name or chart label.
The server and bootstrap charts record the source SHA and pin the server
image index digest. Set
`image.repository` to `<prefix>/remediation-orchestrator-image` and keep the packaged
digest and empty tag. Version stamping can change the digest between a
candidate and its promotion. The publisher leaves the legacy
`<prefix>/remediation-orchestrator` repository untouched.

The relay package records the same source SHA and version and pins the relay
image index digest. Set its `image.repository` to
`<prefix>/remediation-orchestrator-relay-agent` and preserve the digest and empty
tag. The flat relay chart package is renamed to
`remediation-orchestrator-relay-agent-chart` so its repository cannot collide
with the relay image. Its `helm.sh/chart` label changes with the package name;
resource names and selectors retain their original defaults.
Keep the Helm release name, namespace and naming overrides during upgrades and
update chart dependencies and label-based rules. The relay remains a separate
installation, disabled by default and absent from the server Helmfile stack.

If you previously used the relay chart as a dependency with the alias
`remediation-orchestrator-relay-agent-chart` and default naming, set that
dependency's `nameOverride` to `remediation-orchestrator-relay-agent-chart`
before upgrading either chart package to preserve resource names and selectors.

Both components participate in one all-destination preflight. A pre-existing
conflict or unreadable destination blocks every copy, including conflicts in
the relay artifacts. This keeps a version from starting publication with a
known inconsistent destination. Copies are sequential and are not atomic:
a later failure can leave a partial release. Retrying the same build skips
matching digests and completes missing artifacts. This couples publication
readiness while preserving independent installation and upgrades.

Before transferring tag ownership, coordinate with existing publishers. The
workflow queue serializes its own runs and cannot lock an independent registry
writer. Assign one writer to each repository and version; leave existing tags
fixed. Verify downstream references and the renamed chart before switching
publishers.

Before enabling publication, restrict the `dsx-publish` environment to the
`main` branch, secure creation and updates of release refs, and verify that
each job gets an isolated, disposable runner. Set the environment secrets
`NVCR_REGISTRY` (the private `nvcr.io/<org>/<team>` prefix) and `NGC_API_KEY`
(the publisher service key). Keep both out of repository secrets and PR jobs.
Keep all five repositories private and restrict other writers. The workflow
records the source, version and digests in the run log.

The runtime base is shared by the server and relay agent. Publication records
source SHA, selected version, bundle roots and artifact digests. Each chart's
metadata binds its source and version to its exact image index digest; both
platform manifests are verified after copying. Preserve a restricted release
record of those references, index and child manifest digests, chart manifest
digests and build run before release use. Register and scan the final artifacts,
including both image platforms and the OCI chart, with private scanner access.
A successful push alone establishes neither scan coverage nor release approval.

The bundle statement is unsigned build metadata. This workflow does not produce
release signatures, SBOMs or third-party notices. Confirm the applicable runtime
and dependency redistribution approvals, shipped notices and corresponding
source obligations, vulnerability scan results, signed SBOM and artifact
signing requirements before distribution. Keep that release evidence private
where it includes private registry references. These obligations are separate
from publishing and do not add a deployment step.

### Retry and Recovery

Candidate preparation and promotion share a queue that allows one job at a time.
Candidate selection and dispatched CI runs stay outside that queue.

- Rerun a failed **Publish image and charts** run for its original commit.
  For a missed release dispatch, run it on `main` with the existing `tag` and
  its full commit `sha`. This also works after GitHub release publication.
  The publisher checks all destinations first, skips matching digests and
  refuses conflicts. After a partial failure, verify all five references
  before use. Stop on a digest mismatch and investigate the original build.
- Run **Release** from the default branch with an existing RC `tag` and
  `promote=false` to verify the signature and retry candidate checks. A retry
  may start additional CI runs for the same tag.
- Retry manual promotion with the same RC if stable-tag creation succeeded but
  publication failed. The stable tag closes the candidate cycle and must keep
  pointing to that RC. Retries replace the draft body, including any manual edits.
  For wording-only corrections, finish the retry and then edit the published
  GitHub release notes; another promotion is rejected after publication. If the
  corrected notes must be included in the committed source, prepare a new release
  version instead.
- A conflicting existing tag fails. Resolve the version choice rather than
  moving a release tag.

### Unsigned First Candidate

If an unsigned `vX.Y.Z-rc.1` failed before the release branch was created,
recover the first candidate so **Release** can create the branch.

1. Confirm the upstream tag points to the approved starting SHA on `main`.
   Record that SHA. Confirm the failed run dispatched no candidate checks and
   both `release/X.Y.Z` and `vX.Y.Z` are absent.
2. Have a maintainer with upstream tag deletion permission delete the unsigned
   `vX.Y.Z-rc.1` tag. If a ruleset blocks deletion, ask a repository admin or
   ruleset editor to handle the exception and restore any temporary rule changes
   after deletion.
3. Remove any local copy of the unsigned tag. Sign `vX.Y.Z-rc.1` at the recorded
   commit, verify the signature locally, and push the tag.
4. Confirm **Release** creates `release/X.Y.Z` at that exact commit and dispatches
   candidate checks.

If the original tag points to a different commit or a signed `rc.1` still fails
verification after key setup, coordinate a fresh release version with the
release maintainer.
