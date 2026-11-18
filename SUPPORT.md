# Support for NVIDIA Remediation Orchestrator

NVIDIA Remediation Orchestrator (NRO) is Experimental and intended for
evaluation. Maintainers monitor the request routes below on a best-effort
basis.

## Supported versions and environments

- Supported versions or branches: Use the latest release candidate or a
  reviewed commit on `main`.
- Supported platforms and environments: the [prerequisites](README.md#prerequisites)
  for local development: Bazelisk, Docker with Compose and Buildx, and Git.
  Module prerequisites and lifecycles are listed in the [module catalog](MODULES.md).
- Out-of-scope configurations: Deprecated modules (`runbooks`, `insights`, and
  `datainsight`), operator-owned Starlark workflows, private integrations, and
  fork changes. Reproduce suspected upstream defects with the
  [public examples](examples/starlark/) where possible.

## Request routes

- Reproducible bugs: [bug report](https://github.com/dsx-ai-factory/remediation-orchestrator/issues/new?template=bug_report.yml)
- Usage questions: [GitHub Discussions](https://github.com/dsx-ai-factory/remediation-orchestrator/discussions)
- Feature requests: [feature request](https://github.com/dsx-ai-factory/remediation-orchestrator/issues/new?template=feature_request.yml).
  Follow [CONTRIBUTING.md](CONTRIBUTING.md) before starting substantial work.
- NVIDIA product support: through your NVIDIA account team or an applicable
  NVIDIA support agreement.

## Security vulnerabilities

Do not report security vulnerabilities through public issues, discussions, or pull requests. Follow [SECURITY.md](SECURITY.md) to report them privately.
