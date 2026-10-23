---
sidebar_position: 3
description: Pause and resume breakfix workflows during maintenance.
---

# Pause Breakfix Workflows

Use the **Pause** button on the **Break/Fix** > **Maintenance** page to temporarily stop breakfix workflows from starting new runs during maintenance.

## Before you begin

You need permission to administer workflows. Only workflows configured to pause during maintenance are affected. You can review the affected workflows in the **Workflows** table on the Maintenance page.

Pausing does not stop runs that are already in progress.

## Pause workflows

1. Open **Break/Fix** > **Maintenance**.
2. Select **Pause**.
3. Review the workflows that will be paused.
4. Optionally select **Enable maintenance mode for running workflows** to also enable maintenance mode while workflows are paused. Maintenance mode blocks SSH commands on breakfix nodes for running workflows.
5. Select **Pause** to confirm.

The affected workflows stop launching new runs. The page updates to show a **Resume** button.

## Resume workflows

1. Open **Break/Fix** > **Maintenance**.
2. Select **Resume**.
3. Review the workflows that will resume.
4. Select **Resume** to confirm.

If maintenance mode was enabled when workflows were paused, resuming workflows also disables maintenance mode.

## Configure which workflows are affected

To include or exclude a workflow from this operation, open **Workflow Management** and change its **Pause on Maintenance** setting. Changes apply the next time workflows are paused.
