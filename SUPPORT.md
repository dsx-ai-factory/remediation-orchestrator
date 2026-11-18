# Support for NVIDIA Remediation Orchestrator

This document describes how to get help with NVIDIA Remediation Orchestrator
(NRO) and what to expect from upstream support for the runtime, modules, and
Helm deployment. Support under an NVIDIA commercial agreement is governed by
that agreement.

## Support channels

| Channel | Best for | Who | Response expectation |
| --- | --- | --- | --- |
| [Bug report](https://github.com/dsx-ai-factory/remediation-orchestrator/issues/new?template=bug_report.yml) | Incorrect behavior, failed workflows, or crashes | Anyone | Maintainers aim to triage within 3–5 business days |
| [Documentation request or correction](https://github.com/dsx-ai-factory/remediation-orchestrator/issues/new?template=documentation.yml) | Missing, unclear, or incorrect documentation | Anyone | Best effort |
| [GitHub Discussions](https://github.com/dsx-ai-factory/remediation-orchestrator/discussions) | Usage and evaluation questions | Anyone | Best effort |
| [Feature request](https://github.com/dsx-ai-factory/remediation-orchestrator/issues/new?template=feature_request.yml) | New modules, integrations, or other improvements | Anyone | Best effort |
| Private reporting through [SECURITY.md](./SECURITY.md) | Potential security vulnerabilities | Anyone | Follow the NVIDIA PSIRT process |
| NVIDIA support under your commercial agreement or through your NVIDIA account team | Production incidents and contract-governed requests | Customers with an applicable support agreement | Defined in the agreement |

Ask usage questions in GitHub Discussions, not in issues. Use the documentation
form for documentation gaps and errors, and the feature request form for
proposals. Filing a proposal does not commit the project to implementing it;
follow the contribution scope in [CONTRIBUTING.md](./CONTRIBUTING.md). Public
channels are not appropriate for production incidents or confidential
information.

## Support requests and bug reports

A support request asks how to use NRO. A bug report describes incorrect or
unexpected behavior in the project. A workflow that diagnoses a faulty node and
escalates it is not, by itself, a software defect; explain why you believe the
outcome is incorrect.

Before opening a request, search
[existing issues](https://github.com/dsx-ai-factory/remediation-orchestrator/issues)
and check the [README](./README.md) and the [guides](./docs/docs/guides/) for
the relevant guidance.

### What to put in a bug report

Bug reports must include:

- **Version:** the affected release tag or commit. For a source checkout, use
  `git rev-parse HEAD` and describe any local changes.
- **Environment:** the relevant output of `./print_env.sh`, plus the OS,
  architecture, and Bazel or Docker versions if relevant.
- **Reproduction:** the smallest script, configuration, or synthetic data that
  reproduces the problem, the setup it needs, and the exact commands to run.
  Use the local demo where possible.
- **Behavior:** the expected and actual results, with sanitized logs or error
  messages.

Check whether the defect reproduces on current upstream `main` when feasible,
and include the tested commit. Testing `main` is not a prerequisite for filing a
report.

For a workflow that behaved unexpectedly, identify the script and version that
ran, the module calls involved, and the node state before and after the run.

Remove credentials, tokens, connection strings, customer data, and internal
hostnames, endpoints, and cluster names before sharing output. Use consistent
replacements where relationships matter to the reproduction.

### Custom scripts and private integrations

Operators are responsible for their own Starlark workflows, private
integrations, and fork changes. If one of them exposes a suspected upstream
defect, reproduce it with the [public examples](./examples/starlark/) or a
minimal script where possible.

## Upstream community support

NRO maintainers and community provide best-effort upstream support. These are
response targets, not promises to fix a reported problem:

- Maintainers aim to triage new bug issues within **3–5 business days**. Triage
  may mean acknowledging the report, requesting details, or confirming a defect.
- Pull requests aim to receive an initial response within **5 business days**.
  An initial response is not necessarily a full review.
- Unanswered questions, documentation requests, and feature proposals are
  handled on a best-effort basis. There is no hard community-support SLA.
- Security reports receive priority through the private process in
  [SECURITY.md](./SECURITY.md). Response and disclosure follow the
  [NVIDIA PSIRT policies](https://www.nvidia.com/en-us/product-security/psirt-policies/).
  Do not disclose vulnerabilities in public issues or pull requests.

Resolution depends on severity, reproducibility, and maintainer capacity.
Upstream maintainers do not provide production incident support or a guaranteed
fix date. Report defects in third-party components to their owners. For urgent
production incidents, use your operational support channel or an applicable
NVIDIA support agreement.

Follow the [Code of Conduct](./CODE_OF_CONDUCT.md) when participating. See
[CONTRIBUTING.md](./CONTRIBUTING.md) for proposals and code contributions.

## Support lifecycle

NRO supports the latest stable minor series and ships selected bug and security
fixes as patch releases in that series. Publishing a new minor release ends
support for the previous series. See the
[support policy](./RELEASE.md#support-policy) for details and
[Which Version Should I Use?](./RELEASE.md#which-version-should-i-use) to pick a
revision. Versioning, compatibility, and deprecation follow
[GOVERNANCE.md](./GOVERNANCE.md#releases).

## Enterprise and production support

For enterprise support options, contact your NVIDIA account team or visit
[NVIDIA Support](https://www.nvidia.com/en-us/support/). If you have a commercial
support agreement, use its designated route for covered production incidents.
The agreement determines what it covers and its response times. You may also
report an upstream software defect through GitHub after removing confidential
information.

## Escalation paths

| Situation | Next step |
| --- | --- |
| An issue has not received a response within the target | Follow up in the existing issue with the current impact and request maintainer review. [MAINTAINERS.md](./MAINTAINERS.md) identifies the team. |
| A question reveals a software defect | Open a bug report and link the question and reproduction. |
| A new module or behavior change is needed | Open a feature request with the problem and proposed approach; follow [CONTRIBUTING.md](./CONTRIBUTING.md) before implementation. |
| A defect affects the supported minor series | Provide the affected version, reproduction, and any known fix on `main`. |
| A defect affects an end-of-life series | Upgrade to the supported series or use contract-governed support if available. |
| A report may involve a security vulnerability | Follow [SECURITY.md](./SECURITY.md) privately. Stop discussing details publicly and ask a repository administrator to remove any public disclosure. |
