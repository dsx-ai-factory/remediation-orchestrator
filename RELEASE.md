# Release Policy

This document describes how NVIDIA Remediation Orchestrator (NRO) is branched,
versioned, tested, published, and supported. The release manager coordinates QA,
reviews the candidate's check results, and publishes the approved revision.

## TL;DR

- Deploy the latest stable `vX.Y.Z` tag from the current minor release series.
- Use `main` for ongoing development and `vX.Y.Z-rc.N` tags for candidate testing.
- The first RC tag creates branch `release/X.Y.Z`. Subsequent pushes to that branch
  create new RC tags and start candidate checks.
- Release approval happens outside GitHub. Only manual promotion publishes a release.
  The first public preview has the [status and validation scope below](#project-status-and-first-public-release).
- Each patch version has its own branch. Published tags and branches stay fixed.
- Only the current minor series receives patches. Publishing a new minor release
  ends support for the previous series.

## Project status and first public release

Remediation Orchestrator is **Experimental**, available for evaluation and
feedback. APIs, configuration and module interfaces may change incompatibly
unless a module documents stronger guarantees. Evaluate the project in a test
environment before production use. A stable `vX.Y.Z` tag identifies a published
release; it does not change the project's lifecycle designation.

v0.12.0 is the first public release. Version numbering continues from earlier
private releases; a 0.x release can be Experimental without an alpha suffix.
Earlier private validation does not qualify this release for deployment with
DSX. DSX QA approval is not a publication gate for this initial release.
Candidate checks, security and legal review, and the release manager's approval
still apply. This exception does not change the validation process for later
releases.

Publish the Experimental project notice in release notes. Include the first
public release context specifically in v0.12.0 notes. Keep testing schedules out
of the status notice. Record completed validation separately against the exact
revision, configuration and test scope exercised; CI results and earlier private
validation do not establish qualification for other configurations.

Review prerequisites and exceptions in the
[module catalog](docs/docs/reference/module-catalog.md) at the selected tag.
The attached source SBOM identifies recognized third-party dependencies in that
same approved revision. It does not qualify module behavior or supply external
services, diagnostic tools or their licenses. Module prerequisites document
what operators supply at runtime. SBOM generation, attachment and retry
requirements below remain part of publication.

## Module lifecycle

Every module has an effective lifecycle independent of its runtime prerequisites
or loading configuration. Registrations inherit the Experimental project default;
`modules/catalog/metadata.json` records only lifecycle exceptions alongside
prerequisites, limitations and setup links. The generated catalog and Starlark
reference use that shared metadata. The metadata can be read without
constructing modules or connecting to their services. Invalid lifecycle values
fail documentation validation.

| Lifecycle | Meaning and operator guidance |
| --- | --- |
| Experimental | Available for evaluation and feedback. Configuration and interfaces may change incompatibly. Evaluate in a test environment before production use. |
| Production | Maintainers recommend production use under the module's documented conditions and commit to its stated compatibility and maintenance expectations. Use it within those conditions and limits. |
| Deprecated | Maintainers recommend moving away from the module. Follow its replacement or retirement guidance; existing use may continue within its stated maintenance period. |

A Production override must state its supported configuration and limits,
compatibility guarantees and maintenance expectations in its linked guide. It
does not qualify untested configurations. A Deprecated override must name its
replacement or say none exists, describe the maintenance scope, and state any
removal plan. Replacements can span several modules. Deprecation does not
automatically end maintenance. Private prerequisites and incomplete setup
instructions do not establish deprecation.

Keep prerequisites and access restrictions before setup instructions. Name
runtime dependencies outside the source release, how operators obtain access
and licenses, and required versions. If compatible versions have not been
established, say so rather than implying compatibility. State explicitly when a
required service is unavailable to external users. Do not promise a future
public release of a dependency without an existing public commitment.

Module loading is unchanged. Lifecycle designations do not grant or restrict
permission to load a module or its dependencies. Internal deployments can
continue using integrations whose prerequisites they satisfy.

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

Pushing tag `vX.Y.Z-rc.1` at a reviewed commit on `main` creates branch
`release/X.Y.Z` at that commit. All candidates for that version share the branch
while QA and fixes advance it. After publication, leave the branch unchanged.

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

Except for the initial public release described above, minor releases undergo QA of the application as a whole. Patch-release QA focuses
on the fix and affected behavior, with scope based on severity and risk. Every
published release goes through external approval.

### Minor Releases

1. Select a reviewed commit on `main` that contains the release workflows and
   confirm its CI results.
2. Push tag `vX.Y.0-rc.1` at that commit. **Release** creates branch `release/X.Y.0`
   and starts candidate checks.
3. Follow the validation scope for the release, including the initial public-release
   exception above. Normally QA tests that tagged revision. Apply selected fixes to the release branch and
   test subsequent RCs until a candidate is approved.
4. Manually promote the approved RC to stable tag `vX.Y.0` and its GitHub release.

### Patch Releases

Start each patch from the previous stable tag in the supported minor series. For
example, after `v0.11.0`:

1. Create branch `release/0.11.1` from tag `v0.11.0`.
2. Apply the selected fixes, normally through reviewed PRs with passing CI.
3. Push tag `v0.11.1-rc.1` at the resulting commit. Candidate generation waits
   until this first tag exists; **Release** starts checks for that candidate.
4. Complete QA and manually promote an approved RC to `v0.11.1`.

A new branch created automatically from an initial RC must start at a commit on
`main`. Creating a maintenance branch first allows it to carry selected fixes
from the previous stable revision instead.

### Changes During QA

Maintainers or agents manage cherry-picks and release-branch changes. Merge changes
into `main` first where applicable. These workflows do not open backport PRs.
Maintainers decide which changes belong in the release, including features and
breaking changes, and review compatibility and migration needs before promotion.

After `rc.1` exists, **Release candidate** creates the next sequential RC tag for
each new release-branch revision delivered by a push. Commit titles, PR metadata,
and changed file paths do not determine eligibility. Documentation-only and
test-only pushes also create candidates. A push containing several commits creates
one candidate at its tip; retrying the same revision reuses its existing tag.

Each generated tag starts candidate checks. For example, two changes merged
separately can produce `v0.11.0-rc.2` and `v0.11.0-rc.3`. Maintainers may
also push RC tags explicitly. Candidate checks require the preceding RC number
to exist and be an ancestor. An invalid sequence fails the workflow after the
tag is pushed.

### Candidate Checks

Every RC starts **CI**, **Helm**, **MiniSlurm**, **Dependency license check**,
**Apache license headers**, **Secret Scan (Pulse)**, and **CodeQL**
against its tag. Together these run the build, tests, Gazelle/tidy, license
checks, secret scan, and CodeQL analysis on the candidate revision.

Follow the individual runs in Actions. Success of the dispatching job means the
checks were started, not that they passed. Review outstanding security findings;
a successful or skipped scan does not establish that there are no findings.
Checks establish only the behavior they exercise. Apply the release's documented
validation scope; no candidate run publishes a GitHub release.

### Final Publication

Run **Release** from the default branch with `tag=vX.Y.Z-rc.N` and `promote=true`.
This manual action records that approval was obtained outside GitHub. There is
no GitHub approval gate or designated approver list.

The selected RC must belong to the matching release branch; it need not be the
latest RC. The workflow records its SHA before entering the release queue and
rejects a moved tag or an already published version. It creates stable tag
`vX.Y.Z` at that exact SHA, never at an implicitly selected branch tip.

The GitHub release contains source archives, a CycloneDX source dependency SBOM,
and generated notes since the previous stable ancestor release. Its Promotion
section records the approved RC tag, source SHA, and promotion-run URL. See
[SECURITY.md](SECURITY.md#release-dependency-sbom) for the SBOM's coverage.

SBOM generation uses an archive of the approved commit and must succeed before
the stable tag is created. The release remains a draft until the SBOM upload
succeeds. If upload or publication fails, rerun the workflow with the same RC
to finish publishing the draft.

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

While the project is Experimental, APIs, configuration and module interfaces
may change incompatibly unless a module documents stronger guarantees. Follow
[Governance](GOVERNANCE.md#releases) for versioning and migration guidance.
Release notes identify breaking changes and explain migration when behavior or
public interfaces change incompatibly. Maintainers review feature
and breaking changes during release-branch stabilization; candidate automation
does not infer compatibility from commit titles.

[Deprecated public interfaces](GOVERNANCE.md#deprecation-and-project-retirement)
receive migration guidance and a stated removal release. When practical, removal
waits for the next major version.

## Maintainer Operations

### Repository Setup

Configure the GitHub repository for the contribution and release process
described here. Earlier evaluation-only releases retain their original terms.

- Enable GitHub Actions and allow the actions referenced by the release and CI
  workflows. Automation uses the built-in `GITHUB_TOKEN`; no additional release
  token is required. Existing CI credentials are still needed.
- Protect `main` and `release/**` with reviews and existing CI checks. Allow
  release-branch creation before checks have run on the new branch.
- Protect release tags against updates/deletions. Creation rules must allow
  maintainers to push RC tags and workflows to create release branches and tags.

Candidate checks use explicit dispatches with `actions: write`, rather than
relying on workflow-created branch or tag pushes to trigger another workflow.

### Retry and Recovery

Candidate preparation, automatic RC creation, and promotion share a queue that
allows one job at a time. Candidate selection and dispatched CI runs stay outside
that queue.

- Run **Release** from the default branch with an existing RC `tag` and
  `promote=false` to retry preparation and check dispatches. Matching refs are
  reused; an advancing release branch is never reset. A retry may start additional
  CI runs for the same tag.
- Rerun **Release candidate** on its release branch to recover tag creation or
  check dispatches. An existing RC tag at that commit is reused. Stale events
  cannot number a candidate behind the latest RC.
- Retry manual promotion if stable-tag creation succeeded but publication failed.
  The stable tag must match the selected RC. Once the GitHub release is published,
  another promotion is rejected; edit its notes directly if needed.
- A conflicting existing tag fails. Resolve the version choice rather than
  moving a release tag.
