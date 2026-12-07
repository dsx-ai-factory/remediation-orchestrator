## Security

NVIDIA is dedicated to the security and trust of our software products and services, including all source code repositories managed through our organization.

If you need to report a security issue, please use the appropriate contact points outlined below. **Please do not report security vulnerabilities through GitHub.** If a potential security issue is inadvertently reported via a public issue or pull request, NVIDIA maintainers may limit public discussion and redirect the reporter to the appropriate private disclosure channels.

## Reporting Potential Security Vulnerability in an NVIDIA Product

To report a potential security vulnerability in any NVIDIA product:
- Web: [Security Vulnerability Submission Form](https://www.nvidia.com/object/submit-security-vulnerability.html)
- E-Mail: psirt@nvidia.com
    - We encourage you to use the following PGP key for secure email communication: [NVIDIA public PGP Key for communication](https://www.nvidia.com/en-us/security/pgp-key)
    - Please include the following information:
     - Product/Driver name and version/branch that contains the vulnerability
     - Type of vulnerability (code execution, denial of service, buffer overflow, etc.)
     - Instructions to reproduce the vulnerability
     - Proof-of-concept or exploit code
     - Potential impact of the vulnerability, including how an attacker could exploit the vulnerability

While NVIDIA currently does not have a bug bounty program, we do offer acknowledgement when an externally reported security issue is addressed under our coordinated vulnerability disclosure policy. Please visit our [Product Security Incident Response Team (PSIRT)](https://www.nvidia.com/en-us/security/psirt-policies/) policies page for more information.

## Release dependency SBOM

Each stable [GitHub release](https://github.com/dsx-ai-factory/remediation-orchestrator/releases)
includes `nro-source-sbom.cdx.json`, a CycloneDX JSON software bill of materials
generated with Trivy from the exact source revision approved for that release.
The root component records the release version and the commit SHA in the
`nro:source:revision` property.

The inventory covers Go modules and npm dependencies recognized in the source
manifests and lockfiles, including development and documentation dependencies.
The Go manifest is shared with a larger source repository, so it can include
dependencies that this application does not use. License information is limited
to what the scanner can obtain from the archived source files; dependencies are
not installed or built during generation.

This is a source dependency inventory. It does not describe a built binary or
container, container OS packages, or a complete set of Bazel toolchains and
external repositories. The scanner excludes `third_party` and generated-output
directories using the dependency license-check configuration. Third-party
notices remain available separately in [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).

The release workflow verifies the uploaded SBOM against the signed checksum
manifest before publication. See [Verify a source release](RELEASE.md#verify-a-source-release).

## NVIDIA Product Security

For all security-related concerns, please visit NVIDIA's Product Security portal at https://www.nvidia.com/en-us/security
