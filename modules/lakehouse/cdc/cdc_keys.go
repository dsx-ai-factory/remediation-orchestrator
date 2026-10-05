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

// cdc_keys.go — the change-log key scheme, in one place. A segment (one or
// more consecutive committed transactions, see cdc_stager.go) is staged as a
// data object plus a completeness marker:
//
//	txn/<seq>.jsonl  (the segment's transactions, JSON values back to back)
//	txn/<seq>.json   (legacy data object: exactly one transaction, one JSON value)
//	txn/<seq>.done   (zero-byte marker, written last)
//
// <seq> is zero-padded to 20 digits so lexical key order (what List returns)
// is numeric delivery order. The applier consumes marker-gated data objects
// only; the "hwm" high-water key lives outside this scheme.
//
// Why two data suffixes: an applier that predates coalescing recognizes only
// ".json" and decodes exactly one JSON value from it. Writing segments under
// ".jsonl" makes such an applier skip them entirely — an unknown key is not
// marker-gated, so it is never read and never pruned — instead of applying
// the first transaction and pruning the rest. During a rolling upgrade those
// segments simply wait for an upgraded applier, which reads both suffixes.
// With cdc_changelog_coalesce on (the default), the stager writes ".jsonl"
// for every segment, single-transaction ones included; set to false, it
// writes the legacy ".json" object per transaction — the opt-out for an
// environment that wants no mixed-version window while workers predating
// coalescing may still run.

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	txnKeyPrefix  = "txn/"
	txnSegmentExt = ".jsonl" // segment data object (current stager)
	txnLegacyExt  = ".json"  // single-transaction data object (older stagers; read-only now)
	txnMarkerExt  = ".done"
	txnSeqFmt     = "%020d"
)

// txnSegmentKey is the data key the stager writes.
func txnSegmentKey(seq uint64) string {
	return fmt.Sprintf("%s"+txnSeqFmt+"%s", txnKeyPrefix, seq, txnSegmentExt)
}

// txnDataKey is the legacy single-transaction data key, written while
// cdc_changelog_coalesce is off; the applier always reads and prunes it.
func txnDataKey(seq uint64) string {
	return fmt.Sprintf("%s"+txnSeqFmt+"%s", txnKeyPrefix, seq, txnLegacyExt)
}

func txnMarkerKey(seq uint64) string {
	return fmt.Sprintf("%s"+txnSeqFmt+"%s", txnKeyPrefix, seq, txnMarkerExt)
}

// txnMarkerKeyFor returns the marker key paired with a data key of either suffix.
func txnMarkerKeyFor(dataKey string) string {
	base := strings.TrimSuffix(strings.TrimSuffix(dataKey, txnSegmentExt), txnLegacyExt)
	return base + txnMarkerExt
}

// txnListStartAfter returns the changeLog.ListFrom bound that excludes every
// key of sequences <= lastSeq while keeping every key of sequences > lastSeq.
// Within one sequence the suffixes sort ".done" < ".json" < ".jsonl", so the
// segment key is that sequence's last possible key; the 20-digit zero padding
// makes every key of a higher sequence sort after it. lastSeq == 0 (nothing
// consumed yet) lists the whole prefix.
func txnListStartAfter(lastSeq uint64) string {
	if lastSeq == 0 {
		return ""
	}
	return txnSegmentKey(lastSeq)
}

// parseTxnKey splits a change-log key into its sequence and kind.
// ok=false for keys outside the txn/ scheme (e.g. "hwm").
func parseTxnKey(key string) (seq uint64, isMarker bool, ok bool) {
	base, found := strings.CutPrefix(key, txnKeyPrefix)
	if !found {
		return 0, false, false
	}
	switch {
	case strings.HasSuffix(base, txnSegmentExt):
		seq, ok = parseSeq(strings.TrimSuffix(base, txnSegmentExt))
		return seq, false, ok
	case strings.HasSuffix(base, txnLegacyExt):
		seq, ok = parseSeq(strings.TrimSuffix(base, txnLegacyExt))
		return seq, false, ok
	case strings.HasSuffix(base, txnMarkerExt):
		seq, ok = parseSeq(strings.TrimSuffix(base, txnMarkerExt))
		return seq, true, ok
	}
	return 0, false, false
}

func parseSeq(s string) (uint64, bool) {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
