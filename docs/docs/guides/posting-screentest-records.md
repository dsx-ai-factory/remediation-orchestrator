---
sidebar_position: 6
description: Post 3.x screen test result records to Remediation Orchestrator directly from the test framework that produced them, and read them back
---

# Posting Screen Test Records

## Why This Endpoint Exists

A screen test result usually reaches Remediation Orchestrator through a workflow: the test framework
uploads its result file to object storage, and the workflow that dispatched the run
fetches and parses it. That only works for runs Remediation Orchestrator dispatched, because the
workflow supplies the run's identity.

A 3.x test decision record identifies itself — `record_id`, `correlation_id`, and
`framework` are in the document — so it can arrive without a workflow behind it. A test
framework posts the record to Remediation Orchestrator, which validates it against its schema and
keeps the whole record, all in the same request.

The generic script API described in
Receiving External Events is not a fit: it caps
bodies at roughly 64 KB and starts a workflow asynchronously, while a result record
runs to megabytes and the framework wants to know in the response whether its record
was sound.

## The Pattern At A Glance

```mermaid
sequenceDiagram
    participant FW as Test framework
    participant API as Remediation Orchestrator ingest endpoint
    participant DB as test_decision_records

    FW->>API: POST /api/v1/test-dispatch-results/records?tenant={tenant}<br/>X-Nvproxy-Auth-Token + record
    API->>API: Detect version, validate against the schema
    API->>DB: Keep the record as submitted
    API-->>FW: 201 { record_id, content_hash }
```

Everything happens before the response. A `201` means the record is kept.

## The Request Contract

```http
POST /api/v1/test-dispatch-results/records?tenant={tenant}
X-Nvproxy-Auth-Token: <oidc-access-token>
Content-Type: application/json
Content-Encoding: gzip

{ "schema_version": "3.0.0", "record_id": "...", ... }
```

| Part | Contract |
| --- | --- |
| Route | `POST /api/v1/test-dispatch-results/records` |
| Tenant | Required, as the `tenant` query parameter or the `X-Tenant-UUID` header. A request naming no tenant is rejected rather than kept in a default tenant. |
| Auth | `X-Nvproxy-Auth-Token`, carrying a client-credentials token whose application holds the `screentest:ingest` scope. See [Authentication](#authentication-and-provisioning). |
| Body | One 3.x test decision record, in UTF-8. Up to 16 MB by default, measured after decompression. |
| `record_id` | Required: a non-empty string of at most 256 bytes. The record is kept under it. |
| `correlation_id` | Required, under the same rule as `record_id`. It joins the record to its run and to the run's dispatch messages. |
| `Content-Encoding` | Optional; an uncompressed body is accepted. `gzip`, `deflate` (zlib-wrapped or raw), and `zstd` are accepted; anything else is `415`. |
| `dry_run` query | `true` validates the record without keeping anything. A record that fails its schema gets the same `422` as it would without `dry_run`. |

Only 3.x records can be posted. 1.x and 2.x results carry no identity of their own and
keep arriving through the workflow that ran them.

## Responses

Every response the endpoint writes is JSON.

| Status | `status` field | Meaning |
| --- | --- | --- |
| `201 Created` | `stored` | A record not seen before is now kept. |
| `200 OK` | `duplicate` | The same record was already kept. Nothing was written. |
| `200 OK` | `dry_run` | The record was validated and, as asked, not kept. |

```json
{
  "status": "stored",
  "record_id": "v-20260904T080015-774591-c4d8",
  "content_hash": "sha256:cde46e83..."
}
```

### Errors From The Endpoint

Errors carry an `error` message and, when the record itself was rejected, the `stage`
where reading it stopped.

| Status | Meaning |
| --- | --- |
| `400 Bad Request` | No tenant named; `dry_run` is not `true` or `false`; the body is empty, not valid for its `Content-Encoding`, not valid UTF-8, or has no usable `schema_version` (stage `version_detection`); or the record is 1.x or 2.x. |
| `409 Conflict` | A different record is already kept under this `record_id`. `stored_content_hash` in the body names the kept one. See [Redelivery And Corrections](#redelivery-and-corrections). |
| `413 Content Too Large` | The record exceeds the size limit after decompression, or a zstd stream asks for a window larger than that limit (at least 8 MB). |
| `415 Unsupported Media Type` | `Content-Type` is not `application/json`, or the `Content-Encoding` is not `gzip`, `deflate`, or `zstd`. |
| `422 Unprocessable Content` | The record's 3.x version has no schema, or the record does not match it, in which case `violations` lists each place (stage `schema_validation`); its `record_id` or `correlation_id` breaks the rule above, or an object in it repeats a key (stage `parsing`); or it holds a value the database cannot keep, such as an escaped NUL character (`\u0000`) anywhere in the document. |
| `500 Internal Server Error` | Keeping the record failed. Deliver it again. |

### Errors From Shared Request Handling

Every Remediation Orchestrator route shares the same routing and authorization, and they answer some
requests themselves. Their responses carry no `stage`, and some are plain text.

| Status | Body | Meaning |
| --- | --- | --- |
| `401 Unauthorized` | `{"error": "unauthorized"}`, or plain text `Unauthorized` where the deployment requires login | The token is missing or invalid. |
| `403 Forbidden` | `{"error": "forbidden", "scope": "screentest:ingest"}` | The token's application lacks `screentest:ingest`. See [Authentication](#authentication-and-provisioning). |
| `404 Not Found` | Plain text `tenant not found` | The named tenant does not exist. |
| `500 Internal Server Error` | Plain text `Internal Server Error`, or `{"error": "authorization_failed"}` | Remediation Orchestrator failed in a way the endpoint did not catch, or the authorization check itself failed. Deliver it again. |

The reverse proxy in front of Remediation Orchestrator verifies the token before the orchestrator sees the request,
and can refuse it with a response of its own.

## Violations

A violation is a place where the record does not match the JSON Schema for its
`schema_version`. **A record with any violation is rejected with `422` and is not kept.**
The error body lists the violations under `violations`, so the producer sees what to fix
on the post that carries the bad record.

```json
{
  "error": "the body does not match its schema",
  "stage": "schema_validation",
  "violations": [
    {
      "code": "REQUIRED",
      "path": "/started_at",
      "message": "started_at is required"
    }
  ]
}
```

| Field | What it holds |
| --- | --- |
| `code` | The schema rule the record breaks, upper-cased, such as `REQUIRED` or `INVALID_TYPE`. |
| `path` | A JSON pointer (RFC 6901) to the value. For a missing member, it points where the member belongs. |
| `message` | The validator's description of the mismatch. |

At most 100 violations are listed. A record with more ends its list with a `TRUNCATED`
entry that says how many were left out.

Remediation Orchestrator checks the schema and nothing more. Rules of the contract that JSON Schema cannot
express, such as how one part of a record relates to another, are not checked at ingest.

To check a record without keeping it, post it with `?dry_run=true`.

## Redelivery And Corrections

Remediation Orchestrator fingerprints each record as `content_hash`: the SHA-256 of the record in its
[RFC 8785](https://www.rfc-editor.org/rfc/rfc8785) (JSON Canonicalization Scheme) form.
No change of formatting alters it, and any RFC 8785 implementation reproduces it. Posting
the same record twice returns `duplicate` and writes nothing, so a framework can retry
freely after a timeout.

A `record_id` names one record. Posting different content under a `record_id` already
kept is a `409`, and the kept record stays as it was. Send a correction as a new record
that lists the old `record_id` in `supersession_record_ids`, and a retry as a new record
that lists it in `retry_record_ids`.

A record is kept whole, including fields the contract does not define, next to the fields
that identify it. It is kept as parsed JSON, so whitespace and key order are not kept;
the content hash ignores them too. A record that repeats a key within an object is
refused, because only one of the values could be kept.

## Reading Records

Kept records are read back from the same collection, with the `screentest:view` scope.

`GET /api/v1/test-dispatch-results/records/{record_id}` returns one record: the fields that
identify it, `created_at` (when Remediation Orchestrator kept it), and its `document`.
The document comes back as Remediation Orchestrator stores it, so key order and whitespace can differ from
what was posted; its `content_hash` still matches it. Send a `/` in a `record_id` as
`%2F`. A `record_id` the tenant does not keep is `404`.

`GET /api/v1/test-dispatch-results/records` lists summaries of kept records, newest first. A summary
carries no document; fetch a record by its `record_id` for that.

| Parameter | Selects |
| --- | --- |
| `record_id`, `correlation_id`, `producer_run_id` | Exact values, comma-separated for several. `producer_run_id` is the record's own `run_id`. |
| `framework` | The framework's name, exactly. |
| `from`, `to` | When Remediation Orchestrator received the record, RFC 3339, both ends inclusive. |
| `page`, `page_size` | A 1-based page of 1 to 200 records, 100 by default. |

Filters combine. An unknown or blank parameter is `400`, and so is a `page_size` above
200 or a `from` after `to`.

```http
GET /api/v1/test-dispatch-results/records?tenant={tenant}&correlation_id=9f2c14e3-aa11&page_size=50
X-Nvproxy-Auth-Token: <oidc-access-token>
```

```json
{
  "data": [
    {
      "record_id": "v-20260904T090012-118834-9ab2",
      "content_hash": "sha256:5e1f0c7d...",
      "schema_version": "3.0.0",
      "correlation_id": "9f2c14e3-aa11",
      "producer_run_id": "v-20260904T090012-118834-9ab2",
      "parent_run_id": null,
      "framework_name": "veracity",
      "framework_version": "0.2.0",
      "retry_record_ids": null,
      "supersession_record_ids": null,
      "created_at": "2026-09-30T19:42:07.123456Z"
    }
  ],
  "total_count": 1,
  "page": 1,
  "page_size": 50,
  "has_more": false
}
```

A read names its tenant as a post does. One that names none reads the default tenant, as
every Remediation Orchestrator read route does. Errors are JSON with an `error` message, as for posting.

## Posting Dispatch Messages

A requester that asks a framework to run can keep its request beside the records
that answer it. Post each 3.x dispatch message to
`/api/v1/test-dispatch-results/dispatches`, with the same headers, tenant,
compression and `dry_run` as a record. The message is validated against the
dispatch schema for its `schema_version` and kept whole under its `message_id`.
As with records, `message_id` and `correlation_id` are required (a non-empty string
of at most 256 bytes); a message missing either is refused with `422`.

Post the message when it is sent, not when its answer arrives. A run that never
answers is the case a kept dispatch is most useful for.

Responses match the record responses, with `message_id` in place of
`record_id`. A `message_id` is kept once: the same message again is a duplicate,
and a different message under it is a 409. A `TEST_CANCEL` or `TEST_STATUS` is a
new message with its own `message_id` and the run's `correlation_id`.

Read them back with `GET /api/v1/test-dispatch-results/dispatches/<message_id>`,
or list them filtered by `message_id`, `correlation_id`, `kind`, `framework`,
`from` and `to`. A run's dispatches and records share a `correlation_id`, so
filtering both collections by it shows what was asked and what came back.

## Authentication And Provisioning

The endpoint uses the same OIDC client-credentials flow as the script API. Getting a
token is described in
Receiving External Events.

Posting requires the `screentest:ingest` scope, which the `operator` role and above
hold. Reading requires `screentest:view`, which the `viewer` role and above hold, so an
application mapped to `operator` can read what it posts. A client-credentials token
carries no group memberships, so the application gets its role from an explicit client
mapping in the tenant's configuration. **Without one, every post is `403`.**

```toml
[[rbac.client_mappings]]
client_id = "<application client id>"
role = "operator"
```

Remediation Orchestrator trusts the reverse proxy in front of it to have verified the token. On a
deployment running with that verification disabled, the endpoint is unauthenticated.

## Enabling The Module

The endpoint is served by the `testresultstore` module. Both of its settings are
optional, so an empty `[modules.testresultstore]` section enables it.

Example configuration:

```toml
[modules.testresultstore]
max_payload_size = 33554432
```

Defaults from `ModuleConfig`:

| Config | Default |
| --- | --- |
| `max_payload_size` | `16777216` (16 MB), measured after decompression |
| `allow_implicit_tenant` | `false`: a request must name its tenant |

The module needs no other module, so records can be posted to a deployment whose screen
test orchestration is not configured.

## Where To Go Next

- Receiving External Events for the token flow and
  the generic script API.
- `validation/schemas/3.0.0/` for the record contract and worked examples.
