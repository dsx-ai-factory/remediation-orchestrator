// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package registry

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiskStore(t *testing.T) {
	// Create test directory structure
	tempDir := t.TempDir()

	// Create binaries in the expected layout:
	// tempDir/pkg/subpkg/hello/hello_bin_linux_x86_64
	// tempDir/pkg/subpkg/hello/hello_bin_macos_arm64
	helloDir := filepath.Join(tempDir, "pkg", "subpkg", "hello")
	if err := os.MkdirAll(helloDir, 0o755); err != nil {
		t.Fatal(err)
	}

	linuxBinary := filepath.Join(helloDir, "hello_bin_linux_x86_64")
	if err := os.WriteFile(linuxBinary, []byte("linux hello"), 0o755); err != nil {
		t.Fatal(err)
	}

	macosBinary := filepath.Join(helloDir, "hello_bin_macos_arm64")
	if err := os.WriteFile(macosBinary, []byte("macos hello"), 0o755); err != nil {
		t.Fatal(err)
	}

	worldDir := filepath.Join(tempDir, "pkg", "world")
	if err := os.MkdirAll(worldDir, 0o755); err != nil {
		t.Fatal(err)
	}

	worldBinary := filepath.Join(worldDir, "world_bin_linux_x86_64")
	if err := os.WriteFile(worldBinary, []byte("world"), 0o755); err != nil {
		t.Fatal(err)
	}

	store, err := NewDiskStore(tempDir)
	if err != nil {
		t.Fatalf("NewDiskStore failed: %v", err)
	}

	t.Run("ListBinaries", func(t *testing.T) {
		binaries := store.ListBinaries()
		if len(binaries) != 2 {
			t.Errorf("expected 2 binaries, got %d: %v", len(binaries), binaries)
		}

		found := make(map[string]bool)
		for _, name := range binaries {
			found[name] = true
		}

		if !found["hello"] {
			t.Error("hello binary not found")
		}
		if !found["world"] {
			t.Error("world binary not found")
		}
	})

	t.Run("ListPlatforms", func(t *testing.T) {
		platforms, err := store.ListPlatforms("hello")
		if err != nil {
			t.Fatalf("ListPlatforms failed: %v", err)
		}

		if len(platforms) != 2 {
			t.Errorf("expected 2 platforms for hello, got %d: %v", len(platforms), platforms)
		}

		found := make(map[string]bool)
		for _, p := range platforms {
			found[p] = true
		}

		if !found["linux_x86_64"] {
			t.Error("linux_x86_64 platform not found")
		}
		if !found["macos_arm64"] {
			t.Error("macos_arm64 platform not found")
		}
	})

	t.Run("Resolve", func(t *testing.T) {
		checksum, err := store.Resolve("hello", "linux_x86_64")
		if err != nil {
			t.Fatalf("Resolve failed: %v", err)
		}

		if checksum == "" {
			t.Error("expected non-empty checksum")
		}
	})

	t.Run("GetBinary", func(t *testing.T) {
		path, checksum, err := store.GetBinary("hello", "linux_x86_64")
		if err != nil {
			t.Fatalf("GetBinary failed: %v", err)
		}

		if path != linuxBinary {
			t.Errorf("expected path %s, got %s", linuxBinary, path)
		}

		if checksum == "" {
			t.Error("expected non-empty checksum")
		}

		checksum2, _ := store.Resolve("hello", "linux_x86_64")
		if checksum != checksum2 {
			t.Errorf("checksums don't match: %s vs %s", checksum, checksum2)
		}
	})

	t.Run("GetPath", func(t *testing.T) {
		checksum, _ := store.Resolve("hello", "linux_x86_64")

		path, err := store.GetPath(checksum)
		if err != nil {
			t.Fatalf("GetPath failed: %v", err)
		}

		if path != linuxBinary {
			t.Errorf("expected path %s, got %s", linuxBinary, path)
		}
	})

	t.Run("Has", func(t *testing.T) {
		checksum, _ := store.Resolve("hello", "linux_x86_64")

		has, err := store.Has(checksum)
		if err != nil {
			t.Fatalf("Has failed: %v", err)
		}

		if !has {
			t.Error("expected Has to return true")
		}

		has, err = store.Has("nonexistent")
		if err != nil {
			t.Fatalf("Has failed: %v", err)
		}

		if has {
			t.Error("expected Has to return false for non-existent checksum")
		}
	})

	t.Run("Get", func(t *testing.T) {
		checksum, _ := store.Resolve("hello", "linux_x86_64")

		reader, err := store.Get(checksum)
		if err != nil {
			t.Fatalf("Get failed: %v", err)
		}
		defer reader.Close()

		content, err := os.ReadFile(linuxBinary)
		if err != nil {
			t.Fatal(err)
		}

		readContent := make([]byte, len(content))
		n, err := reader.Read(readContent)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}

		if string(readContent[:n]) != string(content) {
			t.Errorf("expected content %q, got %q", content, readContent[:n])
		}
	})

	t.Run("ErrorCases", func(t *testing.T) {
		_, err := store.Resolve("nonexistent", "linux_x86_64")
		if err == nil {
			t.Error("expected error for non-existent binary")
		}

		_, err = store.Resolve("hello", "nonexistent")
		if err == nil {
			t.Error("expected error for non-existent platform")
		}

		_, err = store.GetPath("nonexistent")
		if err == nil {
			t.Error("expected error for non-existent checksum")
		}
	})
}

func TestDiskStore_EmptyDirectory(t *testing.T) {
	tempDir := t.TempDir()

	store, err := NewDiskStore(tempDir)
	if err != nil {
		t.Fatalf("NewDiskStore failed: %v", err)
	}

	binaries := store.ListBinaries()
	if len(binaries) != 0 {
		t.Errorf("expected 0 binaries in empty directory, got %d", len(binaries))
	}
}
