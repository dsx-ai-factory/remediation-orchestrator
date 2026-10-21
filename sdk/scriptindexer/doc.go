// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package scriptindexer provides opt-in analytics and introspection for Remediation Orchestrator script workflows.
//
// # Overview
//
// The scriptindexer enables observability into the orchestrator's Starlark-based workflow executions by
// analyzing Temporal workflow histories and extracting structured events. It operates as a
// background system that replays workflow executions and indexes the results into PostgreSQL
// for querying and analysis.
//
// # Why It Exists
//
// Remediation Orchestrator scripts execute as Temporal workflows, providing durability and fault tolerance.
// However, the raw Temporal history is opaque - it contains low-level execution details but
// lacks semantic understanding of what the script is doing. The scriptindexer bridges this gap by:
//
//   - Replaying workflow histories to extract high-level events (function calls, activities, etc.)
//   - Storing structured data that enables queries like "which workflows called function X?" or
//     "how long did activity Y typically take?"
//   - Providing a foundation for debugging, performance analysis, and usage analytics
//
// # Architecture
//
// The system consists of several cooperating components:
//
//   - Indexer: Replays workflow histories and extracts semantic events
//   - Store: Manages PostgreSQL persistence with efficient bulk operations
//   - Server: Provides HTTP APIs and UI for querying indexed data
//
// # Efficiency at Scale
//
// The scriptindexer is designed to handle high volumes of workflows efficiently:
//
// Batch Processing:
//   - Workflows are indexed in configurable batches (default: 10)
//   - Bulk SQL operations minimize database round-trips
//   - Events are inserted using PostgreSQL COPY for optimal throughput
//
// Smart Prioritization:
//   - Running workflows are indexed first to provide real-time visibility
//   - Recently completed workflows take priority over older ones
//   - Failed indexing attempts are retried with exponential backoff
//
// Deduplication:
//   - Unique constraints prevent duplicate workflow entries
//   - Sequence ID tracking ensures events aren't double-indexed
//   - Version tracking allows re-indexing when analysis logic changes
//
// Resource Management:
//   - Configurable poll intervals prevent overwhelming the system
//   - Jitter on scheduled tasks prevents thundering herd problems
//   - Concurrent workflow and activity limits are respected
//
// # Data Model
//
// The indexer maintains two primary tables:
//
// script_workflow_runs:
//   - Tracks individual workflow executions
//   - Links to script metadata (name, SHA256, version)
//   - Records execution status and timing
//   - Maintains indexing state and error tracking
//
// script_workflow_events:
//   - Stores fine-grained execution events
//   - Preserves event ordering via sequence IDs
//   - Correlates related events (e.g., function calls and returns)
//   - Includes timing information when available
//
// # Configuration
//
// The indexer behavior is controlled via Config:
//
//   - Enabled: Master switch for the entire subsystem
//   - BatchSize: Number of workflows to process per indexing run (1-1000)
//   - PollInterval: How often to check for new workflows
//   - MaxRetries: Retry attempts for transient failures
//   - EnableSchedules: Whether to auto-register Temporal schedules
//
// # Usage
//
// The indexer integrates seamlessly into Remediation Orchestrator:
//
//	indexer := scriptindexer.New(
//	    ctx, store, dbPool, temporalClient, runtime, logger, config, worker, mux,
//	    tenantWorkflowExecutor, runtimeBuilder,
//	)
//
// Once initialized, it automatically:
//   - Registers necessary Temporal workflows and activities
//   - Sets up HTTP endpoints for querying
//   - Schedules periodic indexing tasks
//
// # Querying
//
// The indexed data supports various query patterns:
//
//   - Find all workflows using a specific script
//   - Track function call patterns and frequencies
//   - Analyze activity execution times
//   - Debug workflow failures by examining event sequences
//   - Generate usage reports and analytics
//
// Queries can be performed via:
//   - REST APIs at /api/v1/indexer/workflows and /api/v1/indexer/events
//   - Web UI at /indexer/workflows
//   - Direct SQL queries against the indexed tables
//
// # Limitations
//
//   - Indexing is eventually consistent - new workflows may take time to appear
//   - Large workflows with many events may require significant processing time
//   - Historical data depends on Temporal's retention policies
//   - Re-indexing after schema changes requires manual intervention
package scriptindexer
