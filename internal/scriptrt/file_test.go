// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"context"
	"io"
	"strings"
	"testing"
)

type testFileSource struct {
	content string
}

func (fs testFileSource) OpenFile(context.Context, string, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(fs.content)), nil
}

func readTestFile(t *testing.T, ctx context.Context, sourceName string) string {
	t.Helper()

	rc, err := NewFile("file.txt", sourceName, "id").Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()

	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFileOpenUsesContextRegistryBeforeGlobalRegistry(t *testing.T) {
	sourceName := "context-registry-precedence"
	RegisterFileSource(sourceName, testFileSource{content: "global"})

	registry := NewFileSourceRegistry()
	registry.Register(sourceName, testFileSource{content: "context"})

	got := readTestFile(t, WithFileSourceRegistry(context.Background(), registry), sourceName)
	if got != "context" {
		t.Fatalf("got %q, want context registry content", got)
	}
}

func TestFileOpenContextRegistryDoesNotFallBackToGlobalRegistry(t *testing.T) {
	sourceName := "context-registry-authoritative"
	RegisterFileSource(sourceName, testFileSource{content: "global"})

	_, err := NewFile("file.txt", sourceName, "id").Open(WithFileSourceRegistry(context.Background(), NewFileSourceRegistry()))
	if err == nil {
		t.Fatal("expected context registry miss to fail")
	}
	if !strings.Contains(err.Error(), `file source "context-registry-authoritative" is not registered`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFileOpenFallsBackToGlobalRegistryWithoutContextRegistry(t *testing.T) {
	sourceName := "legacy-global-registry"
	RegisterFileSource(sourceName, testFileSource{content: "global"})

	got := readTestFile(t, context.Background(), sourceName)
	if got != "global" {
		t.Fatalf("got %q, want global registry content", got)
	}
}

func TestFileOpenMissingSourceError(t *testing.T) {
	_, err := NewFile("file.txt", "missing-file-source", "id").Open(context.Background())
	if err == nil {
		t.Fatal("expected missing source error")
	}
	if !strings.Contains(err.Error(), `file source "missing-file-source" is not registered`) {
		t.Fatalf("unexpected error: %v", err)
	}
}
