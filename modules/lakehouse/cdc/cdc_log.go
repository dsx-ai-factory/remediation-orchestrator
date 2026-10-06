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

// cdc_log.go — the durable change-log buffer that decouples the stager (which
// consumes the Postgres logical slot) from the applier (which writes to Delta).
//
// The stager writes one immutable data object per *segment* — one or more
// consecutive committed transactions (cdc_stager.go) — then a small
// completeness *marker*. The slot is only confirmed back to Postgres after the
// marker write succeeds, so a crash can never lose a transaction that the slot
// already advanced past. The applier consumes *marker-gated* objects only.
//
// Implementations: s3Log (cdc_s3.go) and gcsLog (cdc_gcs.go), bucket-backed
// stores shared by all Remediation Orchestrator replicas. SizeBytes is a full listing on both,
// so its callers must rate-limit it (the stager keeps a running estimate). Keep this interface narrow and blob-oriented (no
// CDC semantics here); the key scheme lives in cdc_keys.go. (Unit tests run
// against an in-memory memLog fixture — cdc_memstore_test.go.)

import (
	"context"
	"errors"
)

// errChangeLogKeyNotFound distinguishes a missing key from a transport/store
// failure on Read. Absence is often expected (a fresh run has no "hwm" yet);
// a transient store error never is — callers that would treat the two alike
// (e.g. the stager's seq floor) must check errors.Is against this sentinel.
var errChangeLogKeyNotFound = errors.New("change-log key not found")

// changeLog is a minimal append-style blob store. Keys are forward-slash
// separated paths (S3-style); s3Log and gcsLog are the implementations.
type changeLog interface {
	// Put durably writes a blob under key — a txn's data object, its (empty)
	// completeness marker, or the applier's "hwm" high-water record. It must be
	// atomic: a reader either sees the whole object or nothing.
	Put(ctx context.Context, key string, data []byte) error
	// List returns all keys with the given prefix, lexically sorted. Because keys
	// embed a zero-padded sequence, lexical order is delivery order.
	List(ctx context.Context, prefix string) ([]string, error)
	// ListFrom is List restricted to keys lexically AFTER startAfter (exclusive);
	// startAfter == "" is List. The applier resumes its listing just past the
	// last consumed sequence instead of re-listing the whole prefix every poll:
	// on object stores with ~100 ms per-operation latency the listing itself is
	// otherwise a fixed per-poll cost that grows with the backlog.
	ListFrom(ctx context.Context, prefix, startAfter string) ([]string, error)
	// Read returns the bytes previously written at key.
	Read(ctx context.Context, key string) ([]byte, error)
	// Delete removes a key (idempotent — a missing key is not an error). The
	// applier prunes each transaction's objects once they are durably applied, so
	// the change-log stays bounded by the unconsumed backlog rather than growing
	// forever.
	Delete(ctx context.Context, key string) error
	// SizeBytes returns the current total bytes held, so the stager can fail
	// closed if the backlog exceeds a cap (applier not keeping up).
	SizeBytes(ctx context.Context) (int64, error)
}

// pruneOrphanObjects deletes data objects that never got their completeness
// marker (crash between the data Put and the marker Put). Their transactions
// were never slot-confirmed, so the resumed stream re-delivers them; the orphan
// file would otherwise sit unmarked forever. Best-effort; returns how many were
// removed.
func pruneOrphanObjects(ctx context.Context, cl changeLog, keys []string) int {
	marked := make(map[uint64]bool, len(keys))
	for _, k := range keys {
		if seq, isMarker, ok := parseTxnKey(k); ok && isMarker {
			marked[seq] = true
		}
	}
	pruned := 0
	for _, k := range keys {
		if seq, isMarker, ok := parseTxnKey(k); ok && !isMarker && !marked[seq] {
			if err := cl.Delete(ctx, k); err == nil {
				pruned++
			}
		}
	}
	return pruned
}

// maxChangeLogSeq returns the highest sequence number present among change-log
// keys, so a resumed stager continues numbering PAST the unpruned backlog —
// new txns must never overwrite files the applier has not consumed yet.
func maxChangeLogSeq(keys []string) uint64 {
	var maxSeq uint64
	for _, k := range keys {
		if seq, _, ok := parseTxnKey(k); ok && seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq
}
