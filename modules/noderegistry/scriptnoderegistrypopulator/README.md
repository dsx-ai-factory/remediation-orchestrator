# Script Node Registry Populator

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../../docs/docs/reference/module-catalog.md)
>
> **`scriptnoderegistrypopulator`: Documented setup.** Operator scripts populate the node registry through the documented contract.
> Prerequisites: Deploy a population script that returns the required identifiers for your inventory.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

## Introduction
This module provides a script-based Node Registry populator.  Rather than using fixed logic to populate the registry, it allows you to register a Starlark function that will produce the node inventory.

## Configuration
Both the noderegistry and the syncnoderegistry modules are prerequisites to use the scriptnoderegistrypopulator.  In the config.toml file, this looks like:

```
[modules.noderegistry]

[modules.scriptnoderegistrypopulator]

[modules.syncnoderegistry]
sync_interval = "2m"
populator = "script"
```

The only real configuration, other than including it in the config, is to tell the syncnoderegistry to use.  You do this by specifying `populator = "script"`.

## Scripts
Once the scriptnoderegistrypopulator module is loaded and configured, you need to add the populator function.  This function takes no arguments.  It will populate the node objects, and then pass the results to the callback.

Finally, you need to register this function as the populator.

That looks something like this:

```
def populate_noderegistry():
    print("Populating Node Registry with script nodes...")

    nrnodes = []

    node1 = {
        "datacenter_node_id": "node1",
        "cluster_id": "ne-hel-001",
        "hostname": "hostname1",
        "updated_at": "2025-07-02T12:00:00Z",

        "identifiers": {
            "slurm": {
                "datacenter_node_id": "dcid1",
                "system_node_id": "Alternate System Node ID",
            },
        },
        "tags": [
            "tag1",
            "tag2"
        ]
    }

    nrnodes.append(node1)

    node2 = {
        "datacenter_node_id": "node2",
        "cluster_id": "ne-hel-001",
        "hostname": "hostname2",
        "updated_at": "2025-07-02T12:00:00Z",

        "identifiers": {
            "slurm": {
                "datacenter_node_id": "dcid1",
                "system_node_id": "Alternate System Node ID",
            },
        }
    }

    nrnodes.append(node2)
    
    scriptnoderegistrypopulator.set_nodes(nrnodes)

wf_pnr = register_workflow(populate_noderegistry)

scriptnoderegistrypopulator.set_noderegistry_populator("populate_noderegistry", wf_pnr, data_source = "BCM")

```

This is obviously a static configuration, where in production you'll likely be querying some data source for most of the config.

## Merging system node identifiers
Some modules are capable of providing extra information about their inventory.  If the script node registry is in use and it provides information with the same key, the version provided by the script will take precedence.  If you want another module to provide this info, do not set that key on identifiers.

