# Complete an external NVSentinel validation Job

`kubernetes.complete_validation_job` records an external test result on a
suspended provider Job. It does not run the Job or update ValidationRequest
status. NVSentinel reads the Job result and advances its validation sequence.

Configure `dcgm-diag-test` before `nro-screentest`. The latter must use
`nro-job-provider`, create a suspended Job, and contain exactly one node and one
test. The Job must target that node in `spec.template.spec.nodeName` and have the
ValidationRequest as its controller owner.

Before external validation starts, save the ValidationRequest UID and the
current NRO attempt's `objectName` from `status.testGroups[].attempts`. After the
external test finishes, pass those saved values and the configured provider Job
namespace:

```python
kubernetes.complete_validation_job(
    cluster = "cluster-a",
    request_name = "validation-1",
    request_uid = saved_request_uid,
    node_name = "worker-1",
    namespace = "validation",
    expected_job_name = saved_attempt_object_name,
    succeeded = test_succeeded,
)
```

The function returns the provider Job name. The cluster must be in the tenant's
configured cluster list. Kubernetes permissions must allow reading
ValidationRequests, reading Jobs, listing Pods in the provider namespace, and
patching the Job status subresource.

The operation requires successful DCGM validation for the target node. It
rejects ambiguous groups, a changed request UID, a changed provider attempt,
deleting resources, an unsuspended Job, and any owned Pod. It preserves existing
Job conditions and uses Job UID and resourceVersion tests in one status patch.
The status includes the intermediate and terminal conditions required by recent
Kubernetes versions. An identical terminal result succeeds without another
write while the Job exists. A conflicting result fails. If NVSentinel has
already removed the Job, inspect the recorded ValidationRequest outcome; the
operation returns the Job lookup error.

The activity has one attempt. An uncertain call must be checked before the
workflow calls it again. The saved provider Job name prevents a result from
being applied to a later NVSentinel attempt. Kubernetes has no transaction across
ValidationRequest and Job. The operation checks the request again immediately
before patching the Job, but this does not provide a cross-resource lock. The
Job provider must keep attempt names unique and keep the Job suspended until
NVSentinel removes it. A controller or operator that replaces a Job with the
same name and owner is outside this contract.
