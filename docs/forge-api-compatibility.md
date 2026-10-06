# Forge API compatibility ledger

This ledger records the public-source audit for the legacy Forge adapter. It is
pinned to `NVIDIA/infra-controller-rest` v1.4.3 at commit
`fe82b1604a95a9adfd6513de4eadb7094567961b`, the final public tag before v1.5.
The adapter remains private until every blocker below has an owner-approved
disposition backed by immutable public evidence.

The OpenAPI document uses the default `carbide` path segment. The same pinned
release makes that segment configurable, constructs server routes from the
configured name, and tests the exact value `forge`:

- [API-name configuration](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/configuration_api_name.go#L26-L59)
- [exact `forge` test](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/configuration_api_name_test.go#L14-L30)
- [server route construction](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/api/pkg/api/routes.go#L32-L38)

The Forge rows omit the common `/v2/org/{org}/{api-name}` prefix. The NGC
authentication row instead uses the independently configured
`ngc_auth_base_url`.

## Endpoint inventory

| Method and path | Parameters or body used by Remediation Orchestrator | Immutable public evidence | Result |
| --- | --- | --- | --- |
| `GET /tenant/current` | none | [path and operation](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L366-L397) | Proven |
| `GET /site` | `tenantId`, `pageSize`, `pageNumber` | [path, operation, and queries](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L773-L877) | Proven |
| `GET /machine` | `siteId`, `pageSize`, `pageNumber`, `includeMetadata` | [path, operation, and queries](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L8087-L8287) | Proven |
| `GET /machine/{machineId}` | `includeMetadata` | [path and response](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L8302-L8326), [operation and query](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L8672-L8695) | Proven |
| `PATCH /machine/{machineId}` | `labels` | [operation and body](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L8694-L8812) | Proven |
| `GET /instance` | `siteId`, `pageSize`, `pageNumber` | [path, operation, and queries](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L5657-L6098) | Proven |
| `POST /instance` | instance-create body | [operation](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L6099-L6388) | Endpoint proven; `siteId` body field blocked |
| `GET /instance/{instanceId}` | none | [path and operation](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L6507-L6662) | Proven |
| `DELETE /instance/{instanceId}` | `machineHealthIssue`, `isRepairTenant` | [operation](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L6683-L6707) | Proven |
| `PATCH /instance/{instanceId}` | `labels`, or `triggerReboot` and `rebootWithCustomIpxe` | [operation](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L6708-L6911) | Proven |
| `GET /instance/type/{instanceTypeId}` | none | [path and operation](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L5306-L5375) | Proven |
| `GET /vpc` | `pageSize`, `pageNumber` | [generated request and path](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/api_vpc.go#L268-L376) | Proven |
| `GET /operating-system` | `pageSize`, `pageNumber` | [generated request and path](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/api_operating_system.go#L276-L379) | Proven |
| `GET /subnet` | `siteId`, `pageSize`, `pageNumber` | [generated request and path](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/api_subnet.go#L270-L371) | Proven |
| `GET /vpc-prefix` | `siteId`, `pageSize`, `pageNumber` | [generated request and path](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/api_vpc_prefix.go#L268-L369) | Proven |
| `GET /sshkeygroup` | `siteId`, `pageSize`, `pageNumber` | [generated request and path](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/api_ssh_key_group.go#L270-L371) | Proven |
| `GET {ngc_auth_base_url}/token` | Basic credentials; `service=ngc`; `scope=group/ngc[-stg]:{org}`; response `token` | No immutable pre-v1.5 public source proves the complete request and response contract | Blocked |

## Wire-field inventory

Every JSON name used by the adapter is listed here. A grouped row is proven only
when every field in that row appears in the cited public schema.

| Local payload | JSON fields | Immutable public evidence | Result |
| --- | --- | --- | --- |
| `Tenant` | `id`, `org`, `orgDisplayName`, `capabilities`; capability `targetedInstanceCreation` | [Tenant schemas](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L11975-L12022) | Proven |
| `Site` | `id`, `name`, `status` | [Site](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L12228-L12371) | Proven |
| `VirtualPrivateCloud` | `id`, `name`, `status` | [VPC](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L12912-L13037) | Proven |
| `VPCPrefix` | `id`, `name`, `status` | [VPC Prefix](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L13259-L13328) | Proven |
| `Subnet` | `id`, `name`, `status` | [Subnet](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L13393-L13497) | Proven |
| `OperatingSystem` | `id`, `name`, `status` | [OperatingSystem](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L13850-L14107) | Proven |
| `InstanceType` | `id`, `name`, `description`, `status` | [InstanceType](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L14403-L14483) | Proven |
| `SSHKeyGroup` | `id`, `name`, `status` | [SSHKeyGroup](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L19096-L19193) | Proven |
| `Machine` | `id`, `status`, `health`, `labels`, `instanceId`, `instanceTypeId`, `machineCapabilities`, `metadata`, `statusHistory` | [Machine](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L16658-L16850) | Proven |
| Machine capability | `type`, `name`, `count` | [MachineCapability](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L15974-L16064) | Proven |
| Machine metadata | `dmiData`, `chassisSerial` | [metadata and DMI](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L17003-L17108) | Proven |
| Machine health | `alerts`, `id`, `message` | [health and alert](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L17139-L17244) | Proven |
| Status history | `status`, `updated` | [StatusDetail](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L19074-L19090) | Proven |
| Machine patch | `labels` | [MachineUpdateRequest](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L16900-L16942) | Proven |
| `Instance` response | `id`, `name`, `description`, `tenantId`, `siteId`, `machineId`, `operatingSystemId`, `vpcId`, `status`, `interfaces`, `sshKeyGroups`, `sshKeyGroupIds`, `statusHistory`, `labels` | [Instance](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L14704-L15023) | Proven |
| Instance create | `name`, `description`, `tenantId`, `siteId`, `machineId`, `operatingSystemId`, `vpcId`, `interfaces`, `sshKeyGroupIds`, `allowUnhealthyMachine`, `labels` | [InstanceCreateRequest](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L15178-L15272) | Blocked: `siteId` is absent |
| `Interface` | `macAddress`, `ipAddresses`, `status`, `subnetId`, `isPhysical`, `vpcPrefixId` | [Interface schemas](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L15627-L15794) | Proven |
| Instance patch | `labels`, `triggerReboot`, `rebootWithCustomIpxe` | [InstanceUpdateRequest](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L15423-L15557) | Proven |
| Instance delete | `machineHealthIssue`, `category`, `summary`, `details`, `isRepairTenant` | [delete schemas](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/openapi/spec.yaml#L15585-L15626) | Proven |
| API error | `message`, `data` | [CarbideAPIError](https://github.com/NVIDIA/infra-controller-rest/blob/fe82b1604a95a9adfd6513de4eadb7094567961b/sdk/standard/model_carbide_api_error.go#L20-L28) | Field names proven; `data` type blocked |
| Request-repair alert message | `issue_category`, `summary`, `details` | [compatible Core v0.8.0 construction](https://github.com/NVIDIA/infra-controller-core/blob/9d1d15f096f38f782744a37af80537c89e2d6f6b/crates/api/src/handlers/instance.rs#L298-L311) | Supplemental proof; scope disposition required |
| `BrokenInstance` | `machineId`, `chassisSerial`, `instanceId`, `instanceName`, `model`, `ipAddress`, `site`, `org`, `orgDisplayName`, `message`, `faultInjectionCode`, `rackIdentifier`, `canonicalName`, `instanceStatus`, `instanceStatusUpdateTime`, `machineLabels`, `instanceLabels`, `instanceTypeId`, `instanceTypeName`, `datacenterName`, `clusterId`, `healthAlerts`, `machineStatus`, `serverName` | No Forge schema: this is a Remediation Orchestrator Temporal/Starlark record | Blocked pending explicit scope disposition; all 24 fields preserved |
| `HealthAlertMessage` | `issueCategory`, `summary`, `details` | No Forge schema: this is nested in the Remediation Orchestrator `BrokenInstance` record | Blocked pending explicit scope disposition; all fields preserved |

## Blockers

The following items prevent public classification. They must not be resolved by
changing behavior during source publication.

1. `CreateInstance` serializes the response DTO as its request and explicitly
   sets `siteId`. The pinned `InstanceCreateRequest` does not define `siteId`.
   The owner must provide an immutable public pre-v1.5 contract that defines it,
   approve a behavior-preserving proof strategy, or explicitly accept reliance
   on undocumented unknown-field handling.
2. Legacy NGC authentication uses `GET /token`, the `service` and `scope` query
   parameters, Basic credentials with the `$oauthtoken` username, and a `token`
   response field. Current public NGC documentation describes the production
   flow, but no immutable pre-v1.5 public source was found for the whole contract
   or the former non-production scope. The owner must define whether this API is
   in audit scope or supply immutable evidence.
3. The public error schema defines `data` as an arbitrary object. The adapter
   decodes it as `map[string]string`. The field name is proven, but full type
   compatibility is not.
4. `BrokenInstance` and `HealthAlertMessage` are Remediation Orchestrator Temporal/Starlark
   records rather than Forge REST payloads. Their serialized fields and all 24
   `BrokenInstance` attributes remain unchanged. The owner must explicitly
   exclude these records from the Forge REST proof requirement or identify the
   separate public contract that governs them.
5. The public API proves labels as a string map, and compatible public Core
   source proves the `RequestRepair` message convention. The application-level
   meanings of `NodeRegistry`, `RackIdentifier`, `ServerName`,
   `FaultInjectionCode`, and the label-based test simulation are not Forge REST
   wire contracts. Their audit scope needs owner disposition.
6. The adapter accepts `Repairing` as an instance status after provisioning and
   reboot. The pinned public `InstanceStatus` enum contains `Pending`,
   `Provisioning`, `Configuring`, `Ready`, `Updating`, `Rebooting`,
   `Terminating`, and `Error`, but not `Repairing`. Removing the accepted value
   would change existing Temporal behavior, so immutable legacy evidence or an
   owner disposition is required.

Until all six blockers are resolved, `ci/oss-compliance/private-modules.json`
must continue to classify `forge` as `private`, and its private-surface waivers
must remain in place.
