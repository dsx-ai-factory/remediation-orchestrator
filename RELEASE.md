# Releasing Remediation Orchestrator

A tag identifies a fixed commit. Tag `vX.Y.Z-rc.N` identifies a release candidate;
tag `vX.Y.Z` identifies the stable release. All candidates for one version share
branch `release/X.Y.Z`, which advances as fixes are merged.

## Repository setup

Activate this process after the upstream source-authority handoff. The current
private-preview projection remains governed by its existing contribution policy.

- Configure `RELEASE_AUTOMATION_TOKEN` with repository contents and pull-request
  write access. It must be a token whose branch/tag pushes trigger workflows
  (a dedicated automation account PAT). The default
  `GITHUB_TOKEN` does not trigger ordinary push workflows. Grant workflow write
  permission if the selected revisions modify workflow files.
- Protect `main` and `release/**` with review and the existing CI checks.
- Restrict stable `vX.Y.Z` tag creation to the release automation identity.
  Protect all release tags against updates/deletions.
- Prefer squash merges for automatic backports. For multi-commit PRs, disable
  rebase merging: the recorded merge SHA would identify only the last rebased
  commit. Otherwise, backport those PRs manually.

## Cut a release candidate

1. Select the reviewed commit on `main`. For a maintenance patch, use the commit
   containing the selected fixes on the new release branch described below.
   Verify existing public CI: **Bazel build**, **Bazel test** including the image
   build, **MiniSlurm** where applicable, **Check dependency licenses** where
   applicable, **Check proprietary license headers** while private preview applies,
   and **Secret Scan**. Use the workflow's actual
   conclusions and review outstanding security findings; a skipped or successful
   scan does not establish that there are no findings.
2. Push tag `vX.Y.Z-rc.1` at that exact commit. **Release** creates branch
   `release/X.Y.Z` if it does not already exist and publishes a GitHub prerelease
   with source archives. Creating the branch with the automation token also
   triggers the existing public CI.
3. QA tests the source revision identified by the selected release-candidate tag.

## Patch during QA

Merge fixes into `main` first, with label `port-to::release/X.Y.Z`.
**Release backport** opens a separate cherry-pick PR; review its CI and merge it.
The bot never merges a PR. Conflicts require a manually resolved backport.
`port-to::main` also supports reviewed forward ports from a release branch.

After the first RC tag exists, **Release candidate** preserves the base version
and creates the next RC tag when the range since the previous RC contains a
`fix:` or `perf:` commit and a net change to runtime/build inputs. Bulk pushes are evaluated as a whole, including
when the tip commit only updates documentation. Test-only and documentation-only
ranges do not create candidates. Every commit since the previous RC is checked
for feature or breaking changes; a later fix cannot bypass a rejected change.
The tag push publishes the next prerelease. For example, two fixes merged
separately produce tags `v0.11.0-rc.2` and `v0.11.0-rc.3` on branch
`release/0.11.0`.

## Promote a release candidate

Run **Release** from the default branch with `tag=vX.Y.Z-rc.N` and `promote=true`.
Running manual promotion indicates that approval was obtained outside GitHub.
There is no GitHub approval gate or designated approver list.
The selection job records the candidate SHA before promotion enters the shared
release queue; promotion fails if the tag has moved.

Promotion creates stable tag `vX.Y.Z` at that selected candidate's exact SHA and
publishes a GitHub release with notes since the previous stable ancestor release.
The stable release body records the approved RC tag, source SHA, and promotion run
URL alongside the generated notes. It never substitutes the release branch's
latest commit.

After publishing stable tag `vX.Y.Z`, leave that tag and branch `release/X.Y.Z`
unchanged. For the next patch, manually create a new release branch from the
previous stable tag, then apply the selected fixes before pushing its first
release-candidate tag. Candidate generation waits until that first tag exists.
For example, create branch `release/0.11.1` from tag `v0.11.0`, apply the fixes,
and push tag `v0.11.1-rc.1` at the resulting commit.
Continue with the same candidate testing and promotion process described above.

## Retry and recover

Publication, RC creation, promotion, and backport jobs share a concurrency group
that queues pending runs and allows only one of these jobs to run at a time.
Candidate selection stays outside this group.

- Rerun **Release** from the default branch with the existing `tag`, leaving
  `promote=false`, to publish or repair the corresponding prerelease or stable
  release. It never creates a missing input tag or resets an advancing release
  branch.
- Rerun **Release candidate** on its release branch to recover candidate creation.
  An existing tag for that commit is reused. Stale events cannot number a candidate
  behind the latest RC.
- Run **Release backport** from the default branch with `pull_number` to replay
  a merged PR's current port labels. Existing companion PRs are reused.
- A conflicting existing tag fails; resolve the version choice rather than moving
  a tag. Publication reruns preserve existing release notes and promotion details;
  missing notes are generated. Rerunning manual promotion replaces the promotion
  details and regenerates notes, so retain editorial amendments separately if they
  must be restored.
