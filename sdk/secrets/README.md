# Secrets Package

Secure secrets management for Remediation Orchestrator workflows and activities using Temporal's context propagation mechanism.

## Overview

This package provides a secure way to pass secrets from workflows to activities without exposing secret values in Temporal's workflow history. Workflows explicitly specify which secrets an activity may access, and only the specified secret values become available within the activity execution context.

## Usage

### Declaring Secrets in Configuration

Secrets are declared in the Remediation Orchestrator `config.toml` file under the top-level `[secrets]` section. Secret values may reference environment variables using the `{env:VARIABLE_NAME}` syntax:

```toml
[secrets]
db_password = "{env:DATABASE_PASSWORD}"
api_key = "{env:API_KEY}"
ssh_private_key = "{env:SSH_PRIVATE_KEY}"
```

The environment variables (e.g., `DATABASE_PASSWORD`, `API_KEY`) should be set in the environment where Remediation Orchestrator runs. The config loader resolves these references before the values are used by either the static or dynamic loading path.

### Static and Dynamic Loading

Statically loaded modules use the secrets resolved when Remediation Orchestrator starts. Changing those values requires a restart, preserving the existing static-module behavior.

Dynamically loaded modules bind secrets from the same parsed tenant config used to construct the module. Normal dispatch uses the tenant's active config, while a dispatch with a `ConfigRef` uses that pinned draft config. This keeps module configuration and secret values in one internally consistent snapshot and lets a retry observe a newly activated config. Dispatch reuses a tenant's modules while its config version stays the same, so a changed `{file:}` or `{jsonfile:}` source value reaches dynamic modules when a new config version is activated or the worker restarts. A `{jsonfile_as_file:}` value is a file path that every placeholder-resolving parse of the config rewrites, so a module that rereads that file can see a changed value sooner.

The dynamic tenant secret map is authoritative. An explicitly provided secret that is absent from that map fails without falling back to startup or default-tenant values. Values whose names were not explicitly provided by the workflow are not retained in the activity context.

### In Workflows

Provide secrets before executing activities that need them:

```go
func MyWorkflow(ctx workflow.Context, input MyWorkflowInput) error {
    // Provide secrets for the activity
    ctx = secrets.Provide(ctx, []string{"db_password", "api_key"})
    ...
    // Execute activity with the updated ctx
    err := workflow.ExecuteActivity(ctx, GetUsersActivity, activityInput).Get(ctx, &result)
    ...
}
```

**Note:** 
- Only secret **names** are stored in workflow context
- Secret **values** never appear in workflow code
- Secret provision is cumulative - you can provide more secrets by calling `Provide()` multiple times

### In Activities

Retrieve secret values using `secrets.Get()`:

```go
func GetUsersActivity(ctx context.Context, input GetUsersActivityInput) (*GetUsersActivityOutput, error) {
    // Retrieve provided secret value
    dbPassword, err := secrets.Get(ctx, "db_password")
    if err != nil {
        return nil, fmt.Errorf("failed to get db password: %w", err)
    }

    // Connect to the DB with dbPassword, etc.
}
```

## Security Properties

This implementation provides the following security guarantees:

### 1. **Secret Names are Non-Sensitive**
Secret **names** (e.g., `"db_password"`, `"api_key"`) are treated as non-sensitive identifiers that can be:
- Stored in workflow context (deterministic)
- Passed through Temporal headers
- Visible in Temporal workflow history
- Logged and audited

This is safe because knowing a secret's name does not reveal its value.

### 2. **Secret Values Never Enter Workflow History**
Secret **values** are never:
- Stored in workflow context
- Passed as activity arguments
- Serialized to Temporal's persistent storage
- Visible in Temporal UI or history

Secret values only exist in the activity's runtime `context.Context`, which is never persisted.

### 3. **Explicit Provision**
Workflows must explicitly provide secrets before activities can access them:
```go
// In workflow: declare which secrets this activity needs
ctx = secrets.Provide(ctx, []string{"db_password"})
workflow.ExecuteActivity(ctx, MyActivity, input)
```

Without being explicitly provided, activities cannot access secret values, even if they know the secret names.

### 4. **Activity-Scoped Access**
Secret values are only accessible:
- Within activity execution context
- Through the `secrets.Get()` function
- One secret at a time (no bulk extraction)

The API design makes it difficult to accidentally leak secrets outside activity boundaries.

### 5. **Audit Trail**
Every secret access is logged with contextual information:
- Workflow ID and Run ID
- Activity ID
- Secret name (but not value)
- Timestamp

This enables security auditing and anomaly detection.

## Client and Worker Setup

1. Create a secrets manager using `secrets.NewManager`.
2. Create the context propagator by calling `ContextPropagator()` and passing it into the client options.
3. (WIP) Create the worker interceptor by calling `WorkerInterceptor()` and passing it into the worker options.

See [app.go](../../cmd/maestro/app/app.go#L486) for an example.

## Architecture

The secrets system uses **Temporal's [Context Propagator](https://docs.temporal.io/develop/go/observability#context-propagation) mechanism** to securely pass secret names from workflows to activities:

```
┌────────────────────────────────────────────────────────────────┐
│ WORKFLOW WORKER                                                │
│                                                                │
│  Workflow Context (Deterministic)                              │
│  ┌────────────────────────────────────┐                        │
│  │ Provided Secret Names:             │                        │
│  │ - "db_password"         ✓          │                        │
│  │ - "api_key"             ✓          │                        │
│  │ (values NOT stored here)           │                        │
│  └────────────────────────────────────┘                        │
│                    │                                           │
│                    │ secrets.Provide(ctx, names)               │
│                    ▼                                           │
│         workflow.ExecuteActivity(ctx, ...)                     │
│                    │                                           │
│                    │ InjectFromWorkflow()                      │
│                    ▼                                           │
│  ┌────────────────────────────────────┐                        │
│  │ Temporal Headers                   │                        │
│  │ "provided-secret-names":           │                        │
│  │   ["db_password", "api_key"]       │                        │
│  └────────────────────────────────────┘                        │
└────────────────────┬───────────────────────────────────────────┘
                     │
                     │ (Headers travel with activity task)
                     │
┌────────────────────▼───────────────────────────────────────────┐
│ ACTIVITY WORKER                                                │
│                                                                │
│  ┌────────────────────────────────────┐                        │
│  │ Temporal Headers                   │                        │
│  │ "provided-secret-names":           │                        │
│  │   ["db_password", "api_key"]       │                        │
│  └────────────────────────────────────┘                        │
│                    │                                           │
│                    │ Extract()                                 │
│                    ▼                                           │
│  ┌────────────────────────────────────┐                        │
│  │ Lookup secret values from startup  │                        │
│  │ config or dynamic tenant snapshot  │                        │
│  └────────────────────────────────────┘                        │
│                    │                                           │
│                    ▼                                           │
│  Activity Context (Runtime Only)                               │
│  ┌────────────────────────────────────┐                        │
│  │ Provided Secrets with Values:      │                        │
│  │ - "db_password" → "secret123"      │                        │
│  │ - "api_key"     → "key456"         │                        │
│  │ (stored in runtime context only)   │                        │
│  └────────────────────────────────────┘                        │
│                    │                                           │
│                    │ secrets.Get(ctx, "db_password")           │
│                    ▼                                           │
│              Activity Code                                     │
└────────────────────────────────────────────────────────────────┘
```

### Key Implementation Details

1. **Workflow Side (Provision)**
   - `secrets.Provide()` stores secret **names** in workflow context as a set (`map[string]struct{}`)
   - Secret names are deterministic and can safely be in workflow context
   - Multiple calls to `Provide()` accumulate provided secrets

2. **Propagation (Transport)**
   - `InjectFromWorkflow()` extracts secret names from workflow context
   - Serializes names as a sorted `[]string` to Temporal headers
   - Headers travel with the activity task (not persisted to workflow history)

3. **Activity Side (Value Retrieval)**
   - `Extract()` reads secret names from headers
   - Creates startup-value getter functions for each provided secret
   - Dynamic dispatch replaces those getters from the active or pinned tenant config for that activity attempt
   - A dynamic tenant secret map is authoritative and never falls back to startup values
   - Stores getters in activity context (runtime only)

4. **Access Control**
   - `secrets.Get()` validates that context is an activity context (`activity.IsActivity()`)
   - Returns error if secret was not provided by workflow
   - Logs each access for audit trail
