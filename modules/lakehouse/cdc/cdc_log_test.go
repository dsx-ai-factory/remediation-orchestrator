// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import (
	"context"
	"testing"
)

func TestMemLogSizeAndDelete(t *testing.T) {
	ctx := context.Background()
	d := newMemLog()
	if sz, _ := d.SizeBytes(ctx); sz != 0 {
		t.Fatalf("initial size = %d, want 0", sz)
	}

	dataKey := "txn/00000000000000000001.json"
	markerKey := "txn/00000000000000000001.done"
	if err := d.Put(ctx, dataKey, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := d.Put(ctx, markerKey, nil); err != nil { // 0-byte marker
		t.Fatal(err)
	}
	if sz, _ := d.SizeBytes(ctx); sz != 5 {
		t.Fatalf("size after write = %d, want 5", sz)
	}
	if b, err := d.Read(ctx, dataKey); err != nil || string(b) != "hello" {
		t.Fatalf("read = %q, err %v", b, err)
	}

	// Prune both objects; size returns to 0.
	if err := d.Delete(ctx, dataKey); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, markerKey); err != nil {
		t.Fatal(err)
	}
	if sz, _ := d.SizeBytes(ctx); sz != 0 {
		t.Fatalf("size after delete = %d, want 0", sz)
	}
	// Delete is idempotent.
	if err := d.Delete(ctx, dataKey); err != nil {
		t.Fatalf("idempotent delete: %v", err)
	}
	if keys, _ := d.List(ctx, "txn/"); len(keys) != 0 {
		t.Fatalf("list after prune = %v, want empty", keys)
	}
}
