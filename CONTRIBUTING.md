<a id="contributing-to-maestro"></a>

# Contributing to Remediation Orchestrator

Thank you for your interest in Remediation Orchestrator.

## Distribution and contribution status

This GitHub repository is a generated
source snapshot derived using projection tooling from NVIDIA's primary
Remediation Orchestrator source repository. It is not the source of truth, and changes cannot be
merged into this repository directly because they are replaced by subsequent
projections.

This project is currently not accepting contributions. In particular, pull
requests cannot be merged directly into this repository.

Remediation Orchestrator is governed by the [Apache License, Version 2.0](LICENSE).
NVIDIA-authored source uses `Apache-2.0`, while third-party components remain
governed by their respective licenses. Earlier private-preview releases retain
the evaluation terms shipped with those releases.

## Feedback and proposed changes

You may use [GitHub issues](https://github.com/dsx-ai-factory/remediation-orchestrator/issues) to report
non-security defects or suggest improvements. Search existing issues before
opening a new one, and include enough detail for maintainers to understand and
reproduce the behavior.

A pull request from a fork may be opened to communicate a concrete proposed
change. Such a pull request is a suggestion and review aid, not a contribution
that can be merged into this repository.

If NVIDIA decides to act on a proposal, a maintainer will independently
implement the change in the primary source repository, where it will undergo
the normal internal review and testing process. The change may then appear in a
later projection. Opening an issue or pull request does not guarantee adoption
or a response within a particular timeframe.

Before investing substantial effort in a proposal, open an issue so maintainers
can confirm whether it is appropriate for the project.

## Submitting a pull-request proposal

1. Fork the repository and create a branch from `main`.
2. Keep the proposal focused and explain the problem, the proposed solution,
   and how it was tested.
3. Add or update tests when practical, and run the relevant checks locally. For
   a broad change, use:

   ```sh
   bazelisk build //...
   bazelisk test //...
   ```

   These commands do not cover `helm/`, an independent Bazel module that the
   application root excludes. For a change under `helm/`, run its checks from that
   directory as the
   [Helm validation guide](https://github.com/dsx-ai-factory/remediation-orchestrator/blob/main/helm/VALIDATION.md)
   describes.

4. Do not include confidential, proprietary, personal, or production data.
5. Open the pull request against `main` and acknowledge that it is being
   submitted as a proposal under the process described above.

## Security reports

Do not report security vulnerabilities through an issue or pull request. Follow
the private reporting instructions in [SECURITY.md](SECURITY.md).

## Community standards

All interactions in this repository must follow the
[Code of Conduct](CODE_OF_CONDUCT.md). Keep feedback focused, constructive, and
respectful.
