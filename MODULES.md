# Module catalog

This catalog records module lifecycles for v0.12.0. It does not include detailed prerequisites or setup instructions.

Modules and named families inherit the Experimental project default unless they declare an override. The inventory below shows each lifecycle. Validate modules in your environment before use.

| Lifecycle | Meaning |
| --- | --- |
| Experimental | For evaluation. Interfaces, configuration, and behavior may change incompatibly. |
| Stable | Maintainer-recommended for the documented conditions and guarantees. Review prerequisites before deployment. |
| Deprecated | Avoid new adoption. Read the module's deprecation guidance. |

## Registered modules

| Configuration name | Lifecycle |
| --- | --- |
| `agent` | Experimental |
| `akamai` | Experimental |
| `analysis` | Experimental |
| `archive` | Experimental |
| `bcm` | Experimental |
| `bcm_<name> (named family)` | Experimental |
| `builtins` | Experimental |
| `causalgraph` | Experimental |
| `childworkflow` | Experimental |
| `claim` | Experimental |
| `command` | Experimental |
| `cycletracker` | Experimental |
| `datainsight` | Deprecated |
| `domains` | Experimental |
| `enroot` | Experimental |
| `featureflags` | Experimental |
| `filetransfer` | Experimental |
| `firebird` | Experimental |
| `gcp` | Experimental |
| `globals` | Experimental |
| `history` | Experimental |
| `http` | Experimental |
| `insights` | Deprecated |
| `jira` | Experimental |
| `kubernetes` | Experimental |
| `kv` | Experimental |
| `lakehouse` | Experimental |
| `llm` | Experimental |
| `llm<name> (named family)` | Experimental |
| `logging` | Experimental |
| `messaging` | Experimental |
| `metrics` | Experimental |
| `monitor` | Experimental |
| `mqtt` | Experimental |
| `nautobot` | Experimental |
| `nebius` | Experimental |
| `nico` | Experimental |
| `noderegistry` | Experimental |
| `objectstore` | Experimental |
| `objectstore_<name> (named family)` | Experimental |
| `ocicompute` | Experimental |
| `ociobjectstorage` | Experimental |
| `ocisr` | Experimental |
| `patterns` | Experimental |
| `providerrecidivism` | Experimental |
| `recidivism` | Experimental |
| `redfish` | Experimental |
| `runbooks` | Deprecated |
| `screentest` | Experimental |
| `screentest_results` | Experimental |
| `scriptnoderegistrypopulator` | Experimental |
| `signalstore` | Experimental |
| `slack` | Experimental |
| `slurm` | Experimental |
| `ssh` | Experimental |
| `stringutils` | Experimental |
| `syncnoderegistry` | Experimental |
| `teleport` | Experimental |
| `temporal` | Experimental |
| `testing` | Experimental |
| `touchless` | Experimental |
| `validation` | Experimental |
| `workflows` | Experimental |

Names are configuration registrations. They can differ from Go package names. Named families accept operator-chosen suffixes. The family lifecycle applies to those instances. Exact registrations use their own overrides or the project default. Builtins and auto-loaded registrations also appear in this inventory.

## Deprecated modules

### datainsight

Deprecated because it couples scheduled PostgreSQL snapshots to Databricks storage. Retained as an implementation reference for future replacement modules. No removal release is scheduled. Avoid new adoption.

### insights

Deprecated because it combines host-state collection with deployment-specific reporting and policy. Retained as an implementation reference for future replacement modules. No removal release is scheduled. Avoid new adoption.

### runbooks

Deprecated because it bundles infrastructure-specific diagnostics and recovery with their execution dependencies. Retained as an implementation reference for future replacement modules. No removal release is scheduled. Avoid new adoption.
