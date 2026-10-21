// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package testdata shares the aggregation regression fixture with private schema tests.
package testdata

// LegacyCombinedResults preserves the exact persisted bytes independently of JSON formatters.
const LegacyCombinedResults = `{
  "id": "00000000-0000-4000-8000-000000000001",
  "schema_version": "1.0.2",
  "workflow": "example-workflow",
  "name": "00000000-0000-4000-8000-000000000001",
  "members": [
    "example-node"
  ],
  "member_names": [
    "example-node"
  ],
  "failed_members": [],
  "date_time": 1700000000,
  "passed": true,
  "results_file": null,
  "messages": null,
  "results": {
    "artifacts/example/results.json": {
      "result": "PASS",
      "category": "SCREEN_TEST",
      "message": "Example validation passed",
      "shoreline": {
        "node_id": "example-node",
        "cluster_name": "example-cluster",
        "notebook_id": "example-notebook",
        "notebook_run_id": "example-run"
      },
      "wfrun": {
        "name": "example-test",
        "image": "example.invalid/screen-test:1",
        "command": "/opt/bin/wrappers/example-test",
        "version": "1",
        "start": "2023-11-14T22:13:20Z",
        "end": "2023-11-14T22:14:20Z",
        "timings": [],
        "trace": "example-trace"
      },
      "raw_result": {
        "result": "PASS",
        "category": "SCREEN_TEST",
        "message": "Example validation passed",
        "shoreline": {
          "node_id": "example-node",
          "cluster_name": "example-cluster",
          "notebook_id": "example-notebook",
          "notebook_run_id": "example-run"
        },
        "wfrun": {
          "name": "example-test",
          "image": "example.invalid/screen-test:1",
          "command": "/opt/bin/wrappers/example-test",
          "version": "1",
          "start": "2023-11-14T22:13:20Z",
          "end": "2023-11-14T22:14:20Z",
          "timings": [],
          "trace": "example-trace"
        },
        "raw_result": {
          "provider_context": "preserved"
        }
      }
    }
  }
}`
