// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartRejectsMissingBinariesWithoutCreatingState(t *testing.T) {
	root := t.TempDir()
	_, err := Start(t.Context(), Config{
		BinariesPath: filepath.Join(root, "missing"),
		TempDir:      root,
	})
	if err == nil || !strings.Contains(err.Error(), "PostgreSQL executable") {
		t.Fatalf("Start error = %v, want missing executable", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("failed startup created state: %v", entries)
	}
}

func TestStartRespectsAlreadyCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Start(ctx, Config{BinariesPath: t.TempDir(), TempDir: t.TempDir()})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Start error = %v, want context.Canceled", err)
	}
}

func TestCloseDoesNotRemoveDataWhenStopFails(t *testing.T) {
	root := t.TempDir()
	owned := filepath.Join(root, "postgres")
	if err := os.Mkdir(owned, 0o700); err != nil {
		t.Fatal(err)
	}
	want := errors.New("stop failed")
	instance := &Instance{directory: owned, stop: func() error { return want }}
	if err := instance.Close(); !errors.Is(err, want) {
		t.Fatalf("Close error = %v, want %v", err, want)
	}
	if _, err := os.Stat(owned); err != nil {
		t.Fatalf("data removed while server might still be running: %v", err)
	}
	instance.stop = func() error { return nil }
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(owned); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owned directory remains after successful stop: %v", err)
	}
	if err := instance.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("parent directory changed: %v", err)
	}
}
