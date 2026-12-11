# Object storage credentials

The `objectstore` module and named `objectstore_*` modules support S3-compatible
storage and Google Cloud Storage. Each module configures its own credentials.

## S3 with a web identity token

For an S3 destination that uses AWS role credentials, configure a JWT file and
the role permitted to use that identity:

```toml
[modules.objectstore_results]
backend = "s3"
bucket_name = "example-results"
base_endpoint = "https://s3.us-east-2.amazonaws.com"
region = "us-east-2"
role_arn = "arn:aws:iam::123456789012:role/example-writer"
web_identity_token_file = "/var/run/objectstore/jwt_svid"
```

`web_identity_token_file` points to an OIDC identity JWT readable by the
Remediation Orchestrator process. AWS must trust the issuer and accept the
token's subject and audience for the configured role. We recommend rotating
the JWT before it expires so a valid token is available for each STS exchange.
The role also needs permissions for the destination bucket.

The AWS SDK reads the JWT file when it requests temporary credentials from STS
using `AssumeRoleWithWebIdentity`. Remediation Orchestrator caches the
credentials and sets the refresh point before their STS expiration. The next
S3 request after the refresh point rereads the JWT file and exchanges the token
for fresh credentials. S3 requests use the temporary credentials for signing.
Web Identity sessions use the role session name `nro-session`.

Set `web_identity_session_duration` to request a specific lifetime from STS,
for example `web_identity_session_duration = "2h"`. When omitted, STS selects
its default. The IAM role must allow the requested duration. The identity
provider can further limit the actual session lifetime.

If the exchange fails, Remediation Orchestrator returns the refresh error to
the requesting S3 operation. A later request can retry the exchange.

A Web Identity presign must fit within the actual remaining lifetime of the
session that signs it. If the signing session has too little time left, the
provider retries once with fresh credentials. A duration beyond the AWS STS
maximum or the lifetime of the fresh session returns a non-retryable
`InvalidDuration` in workflow calls.
Refreshing credentials does not extend previously issued URLs or upload forms.

`filetransfer.upload_directory` requests a one-hour upload form. Request a
longer STS session so the signing credentials have at least one hour remaining
when the form is created. Workflows that require 168-hour
presigns can continue to use a module that signs directly with long-lived S3
access keys.

`web_identity_token_file` must be an absolute non-root path and requires
`role_arn` and `region`. It cannot be combined with `access_key_id` or
`secret_access_key`. The file is read at runtime, allowing module loading
before the JWT file is provisioned.

The S3 `base_endpoint` configures storage requests separately from the STS
credential exchange. An S3-compatible endpoint must support the credentials
chosen for it; S3 API compatibility alone does not imply support for AWS role
credentials or JWT bearer authentication.

## S3 with static keys

Existing configurations can continue to provide `access_key_id` and
`secret_access_key`. With `role_arn` set, these keys authenticate an STS
`AssumeRole` request with the session name `maestro-session`. Without
`role_arn`, these keys sign S3 requests directly.

## Google Cloud Storage

The `gcs` backend uses Google application default credentials or its existing
`credentials_file` setting. `web_identity_token_file` applies only to the S3
backend.
