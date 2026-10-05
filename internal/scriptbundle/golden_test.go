// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

//go:embed all:testdata/golden_bundle testdata/golden_digest.txt testdata/golden_payload.json
var goldenFixtures embed.FS

func TestBundleGoldenContract(t *testing.T) {
	directory := t.TempDir()
	copyEmbeddedTree(t, goldenFixtures, "testdata/golden_bundle", directory)
	writeTestFile(t, filepath.Join(directory, repositoryManifestFilename), "schema_version: 1\n")

	bundle, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
	if err != nil {
		t.Fatalf("LoadFromManifest() error = %v", err)
	}

	wantPayload, err := goldenFixtures.ReadFile("testdata/golden_payload.json")
	if err != nil {
		t.Fatalf("ReadFile(golden payload) error = %v", err)
	}
	var expectedPayload ScriptBundlePayload
	if unmarshalErr := json.Unmarshal(wantPayload, &expectedPayload); unmarshalErr != nil {
		t.Fatalf("Unmarshal(golden payload) error = %v", unmarshalErr)
	}
	if !reflect.DeepEqual(bundle.Payload, expectedPayload) {
		t.Fatalf("payload = %#v, want golden %#v", bundle.Payload, expectedPayload)
	}

	wantDigest, err := goldenFixtures.ReadFile("testdata/golden_digest.txt")
	if err != nil {
		t.Fatalf("ReadFile(golden digest) error = %v", err)
	}
	if got, want := bundle.Digest.String(), strings.TrimSpace(string(wantDigest)); got != want {
		t.Fatalf("bundle digest = %q, want %q", got, want)
	}
}

func TestBundleDigestIgnoresFileOrderSourcePathsAndOrigin(t *testing.T) {
	first, err := Validate(context.Background(), ScriptBundlePayload{
		SchemaVersion: PayloadSchemaVersion,
		Manifest: ScriptBundleManifest{
			SchemaVersion: ManifestSchemaVersion,
			Scripts:       ScriptSelection{Root: DefaultScriptsRoot},
			Compatibility: ScriptBundleCompatibility{
				RequiredModules: []string{"temporal", "noderegistry"},
			},
		},
		Files: []ScriptBundleFile{
			{Path: "scripts/one/a.star", Content: "value = 1\n"},
			{Path: "scripts/b.star", Content: "value = 2\n"},
		},
		Origin: &ScriptBundleOrigin{
			DeliveryKind:  "push",
			DirtyWorktree: true,
		},
	})
	if err != nil {
		t.Fatalf("Validate(first) error = %v", err)
	}

	second, err := Validate(context.Background(), ScriptBundlePayload{
		SchemaVersion: PayloadSchemaVersion,
		Manifest: ScriptBundleManifest{
			SchemaVersion: ManifestSchemaVersion,
			Scripts:       ScriptSelection{Root: "workflows"},
			Compatibility: ScriptBundleCompatibility{
				RequiredModules: []string{"noderegistry", "temporal"},
			},
		},
		Files: []ScriptBundleFile{
			{Path: "workflows/b.star", Content: "value = 2\n"},
			{Path: "workflows/two/a.star", Content: "value = 1\n"},
		},
	})
	if err != nil {
		t.Fatalf("Validate(second) error = %v", err)
	}
	if first.Digest != second.Digest {
		t.Fatalf("equivalent bundle digests differ: %s != %s", first.Digest, second.Digest)
	}
}

func TestBundleDigestChangesWithSemanticContent(t *testing.T) {
	first, err := Validate(context.Background(), validPayload(
		ScriptBundleFile{Path: "scripts/example.star", Content: "value = 1\n"},
	))
	if err != nil {
		t.Fatalf("Validate(first) error = %v", err)
	}
	second, err := Validate(context.Background(), validPayload(
		ScriptBundleFile{Path: "scripts/example.star", Content: "value = 2\n"},
	))
	if err != nil {
		t.Fatalf("Validate(second) error = %v", err)
	}
	if first.Digest == second.Digest {
		t.Fatalf("different content produced the same digest %s", first.Digest)
	}
}

func copyEmbeddedTree(t *testing.T, source fs.FS, sourceRoot, destination string) {
	t.Helper()
	err := fs.WalkDir(source, sourceRoot, func(sourcePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relativePath, err := filepath.Rel(sourceRoot, sourcePath)
		if err != nil {
			return err
		}
		targetPath := filepath.Join(destination, relativePath)
		if entry.IsDir() {
			return os.MkdirAll(targetPath, 0o755)
		}
		contents, err := fs.ReadFile(source, sourcePath)
		if err != nil {
			return err
		}
		return os.WriteFile(targetPath, contents, 0o644)
	})
	if err != nil {
		t.Fatalf("copyEmbeddedTree() error = %v", err)
	}
}
