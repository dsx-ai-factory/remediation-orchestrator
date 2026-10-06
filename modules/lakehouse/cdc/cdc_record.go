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

// cdc_record.go — the shape of a raw CDC Delta row, shared by the seed and the
// applier so a given logical value serializes identically regardless of path.
//
// Raw table = source columns + 4 CDC metadata columns. The v_bg_* view dedups by
// key ordered by (_cdc_commit_lsn, _cdc_change_index), drops delete tombstones,
// and uses _cdc_is_seed only as a same-position tiebreaker (a real CDC change at
// the boundary LSN wins over the seed row).

const (
	cdcColOp          = "_cdc_op"           // insert | update | delete
	cdcColCommitLSN   = "_cdc_commit_lsn"   // bigint
	cdcColChangeIndex = "_cdc_change_index" // int (position within the txn)
	cdcColIsSeed      = "_cdc_is_seed"      // boolean
)

// cdcMetaColTypes returns PG-type names for the metadata columns so
// pgTypeToDeltaType maps them to the right Delta types when the table is created.
func cdcMetaColTypes() map[string]string {
	return map[string]string{
		cdcColOp:          "text",
		cdcColCommitLSN:   "bigint",
		cdcColChangeIndex: "integer",
		cdcColIsSeed:      "boolean",
	}
}

// KNOWN LIMITATION: a key-changing UPDATE emits only the update record under
// the NEW key — no delete tombstone for the OLD key — so a stale row for the
// old key value stays visible in v_bg_* until the next re-seed (which
// truncates raw tables). Remediation Orchestrator's schema does not update primary keys in
// practice; a future change expands such updates into tombstone+update.

// recordFromChange builds the raw Delta row for one streamed change. For a delete
// only the key columns are present (the rest are absent → NULL in Delta), which
// is the tombstone the view filters out.
func recordFromChange(c decodedChange) map[string]any {
	rec := make(map[string]any, len(c.New)+4)
	if c.Op == opDelete {
		for k, v := range c.Key {
			rec[k] = v
		}
	} else {
		for k, v := range c.New {
			rec[k] = v
		}
	}
	rec[cdcColOp] = string(c.Op)
	rec[cdcColCommitLSN] = int64(c.CommitLSN)
	rec[cdcColChangeIndex] = c.ChangeIndex
	rec[cdcColIsSeed] = false
	return rec
}

// recordFromSeed builds the raw Delta row for a seed row: op=insert, stamped at
// the consistent point C and marked as seed (so a same-LSN CDC change wins).
func recordFromSeed(row map[string]any, c uint64) map[string]any {
	rec := make(map[string]any, len(row)+4)
	for k, v := range row {
		rec[k] = v
	}
	rec[cdcColOp] = string(opInsert)
	rec[cdcColCommitLSN] = int64(c)
	rec[cdcColChangeIndex] = 0
	rec[cdcColIsSeed] = true
	return rec
}
