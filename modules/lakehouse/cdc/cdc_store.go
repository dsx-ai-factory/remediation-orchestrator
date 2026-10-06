// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_store.go — the CDC state store: one namespace that holds BOTH the
// root-level coordination blobs (the run manifest, the prepare-source
// prior-state artifact) and the per-run change-log namespaces.
//
// Two backends, selected by cdc_changelog_backend: s3Store (cdc_s3.go — rook
// RGW in-cluster, MinIO, AWS) and gcsStore (cdc_gcs.go — native GCS over
// ADC/Workload Identity, no static keys). Every Remediation Orchestrator replica sees
// the same state, so the stager/applier can run wherever Temporal schedules
// them. Everything the pipeline persists outside Postgres/Delta flows through
// this interface; nothing else may touch the bucket directly, or a multi-pod
// deployment silently splits state across pods. (Unit tests substitute an
// in-memory memStore — cdc_memstore_test.go.)

import (
	"context"
	"regexp"
)

// cdcStore is the backend-neutral state namespace. Root state names and run
// IDs never contain slashes; per-run object keys are the changeLog's concern.
type cdcStore interface {
	// readState returns a root-level blob, or (nil, nil) when it does not exist.
	readState(ctx context.Context, name string) ([]byte, error)
	// writeState durably (and atomically) writes a root-level blob.
	writeState(ctx context.Context, name string, data []byte) error
	// deleteState removes a root-level blob (idempotent).
	deleteState(ctx context.Context, name string) error
	// listRuns returns the run namespaces currently present (root blobs are
	// not runs and are never listed).
	listRuns(ctx context.Context) ([]string, error)
	// deleteRun removes a run namespace and everything under it.
	deleteRun(ctx context.Context, runID string) error
	// changeLogFor opens the per-run change-log namespace.
	changeLogFor(runID string) (changeLog, error)
	// where describes the store location for logs and error messages.
	where() string
	// close releases the backend client. GCS holds gRPC connections and
	// goroutines; S3/mem are no-ops. Under the dynamic module loader every
	// activity dispatch constructs a fresh Service, so anything opened
	// per-dispatch MUST be closed per-dispatch or it accumulates for the
	// worker lifetime (review afa7e757 — the PG-pool sibling of the same
	// lifetime bug was fixed in 18be47990c).
	close() error
}

// runIDPattern matches the run-namespace names this pipeline creates
// (time.Now().UTC().Format("20060102T150405Z"), createSlotAndRecord).
var runIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)

// isCDCRunID reports whether a listed namespace is one of OUR run
// directories. The real backends' listRuns MUST filter on it: with an empty
// prefix on a SHARED bucket, every top-level prefix would otherwise be
// treated as a CDC run and gcSupersededRuns would recursively delete
// unrelated data (review 0fb6194a). The in-memory test fixture is exempt —
// only our code writes into it.
func isCDCRunID(name string) bool { return runIDPattern.MatchString(name) }

// newCDCStore builds the store for the configured backend: "s3" (rook RGW
// in-cluster, MinIO on the local rig, AWS — static env credentials, see
// cdc_s3.go) or "gcs" (native GCS over ADC / GKE Workload Identity, see
// cdc_gcs.go). It constructs the backend client, so callers on hot paths
// should hold one instance rather than re-create per call. Unit tests inject
// an in-memory memStore directly (cdc_memstore_test.go) rather than going
// through here.
func newCDCStore(ctx context.Context, mc *ModuleConfig) (cdcStore, error) {
	switch mc.CDCChangeLogBackend {
	case "gcs":
		return newGCSStore(ctx, mc)
	default: // "", "s3" — Validate rejects anything else at startup
		return newS3Store(ctx, mc)
	}
}
