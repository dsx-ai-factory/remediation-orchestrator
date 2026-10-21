# Blue-Green Script Deployment FAQ

## What is blue-green deployment for script workflows?

Blue-green deployment allows gradual rollout of new **script versions** by splitting traffic between a **Blue Deployment** (a pinned version) and a **Green Deployment** (the latest version). For example, you can send 20% of script workflow executions to the new version while keeping 80% on the pinned version.

**Important**: This only applies to workflows executed from Starlark scripts (script-workflow). Other workflow types are not affected.

> **Note on terminology**: The UI uses "Blue Deployment" and "Green Deployment", but the backend code and database (`script_versions_config`) still use the original `stable` and `latest` designations. Blue Deployment = `stable`, Green Deployment = `latest`.

## How does it work?

1. **Version selection**: When a script workflow starts, the system selects which script version to use based on recent workflow distribution
2. **Predictive routing**: The algorithm looks at the last 100 workflow executions and chooses the version that gets closer to the target percentage
3. **Automatic adjustment**: Each workflow execution is tracked with its script ID, and future workflows are routed to maintain the target split

## What is "Latest"?

**Latest** is ALWAYS the most recently uploaded version of a script. You **cannot** manually designate a version as Latest — it happens automatically when a new version is uploaded. The Latest version is indicated by a green "Latest" badge in the UI.

## What is a "Blue Deployment"?

A **Blue Deployment** is a version you explicitly designate as pinned with a traffic percentage. Any version can be set as the Blue Deployment. If the Latest version is set as the Blue Deployment, it is forced to 100% traffic (the slider is disabled).

## What is a "Green Deployment"?

A **Green Deployment** is automatically assigned to the Latest version when a non-latest version is set as the Blue Deployment. You cannot manually designate a Green Deployment — it is created atomically in the same database transaction as the Blue Deployment.

## How does traffic splitting work?

When you set a Blue Deployment to X%, the Green Deployment automatically gets (100-X)%. The percentages always add up to 100%. If you set the Blue Deployment to 0%, it clears both the Blue and Green Deployments.

## What happens when I set the Latest version as Blue Deployment?

The Latest version is forced to 100% traffic — the slider is disabled in the UI and the server rejects any percentage below 100%. No Green Deployment is created since the Latest version IS the Blue Deployment (there is no separate complement version).

## What happens when I set a non-latest version as Blue Deployment?

The system atomically (in a single database transaction):
1. Removes any existing Blue/Green designations
2. Sets the chosen version as Blue Deployment at your specified percentage
3. Automatically designates the Latest version as Green Deployment at the complement percentage

## What happens when I clear a Blue Deployment?

Clearing a Blue Deployment also clears the Green Deployment. All designations are removed atomically, and 100% of traffic goes to the latest script.

## Can I set a version to less than 100% if there's no complement?

No. The system enforces that traffic percentages must add up to 100%. You'll get an error: `"complement version not found and percentage (X%) is less than 100"`.

You must have both Blue and Green Deployments configured before you can split traffic.

## What happens to existing scripts?

Nothing automatically. Scripts continue to run on their latest version at 100% until you explicitly configure a Blue Deployment.

## What happens when a new script version is deployed?

When you deploy a new version:
1. The new version automatically becomes "Latest"
2. Traffic configuration:
   - If no Blue Deployment is configured: the Latest version gets 100% traffic
   - If a Blue Deployment is configured: the new Latest version inherits the previous Green Deployment's traffic %
3. The previous Latest version loses its Green Deployment designation

## What happens to running workflows when a new version is deployed?

Running workflows continue executing on their originally-selected script version. Only **new** script-workflow executions are routed based on the updated configuration.

## How do I configure blue-green traffic for a script?

1. Click "Set as Blue Deployment Version" on any version
2. If the version is the Latest, it is set at 100% automatically
3. If the version is not the Latest, adjust the slider to set the desired percentage — the Latest version automatically becomes the Green Deployment with the complement percentage

## How do I roll back to the Blue Deployment version?

Set the Blue Deployment to 100% traffic. This gives the Green Deployment 0% traffic, effectively routing all new workflows to the Blue Deployment version.

## What happens with scheduled workflows?

Scheduled workflows (created with `temporal.schedule()`) respect blue-green routing. Each time a schedule triggers, the script workflow is routed according to the current traffic split.

## How does blue-green interact with `load()` dependencies?

Blue-green routing applies to the **root script** (the script that registers the workflow). Each `load()` edge is **pinned at upload time** to a specific dependency `script_id` and stored on `script_dependencies.dependency_script_id`.

This pinned dependency behavior applies to newly created script versions; older unpinned versions keep legacy latest-by-name resolution.

When a workflow runs, the root version chosen by blue-green routing transitively determines every dependency it loads — the closure is reconstructed by walking the pinned edges, not by name lookup against the latest. This means:

- Setting an older version as the Blue Deployment runs that version with the dependency content it was uploaded with, even if newer utility versions exist.
- Uploading a new version of a utility (e.g. `tools.star`) does **not** retroactively change which utility content existing root versions load. Older roots stay pinned to the utilities they were uploaded against. New uploads pin to whatever is latest at upload time.
- To make a root pick up a new utility version, re-upload the root. If its content is unchanged but its dependency pins differ, the upload still creates a new root version.

## Are concurrent percentage updates safe?

Yes. Updates use PostgreSQL advisory locks (`pg_advisory_xact_lock`) to serialize concurrent updates to the same script, preventing race conditions. The Green Deployment upsert and all config changes happen within the same transaction.

## How is workflow distribution tracked?

The `script_workflow_runs` table records which script version (by `script_id`) executed each workflow. The routing algorithm queries the last 100 workflow executions to maintain the target distribution.
