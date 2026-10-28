// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptbundle

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadFromManifest_ReadsScriptsAndIgnoresRegularNonScripts(t *testing.T) {
	directory := t.TempDir()
	writeTestFile(t, filepath.Join(directory, ManifestFilename), "schema_version: 1\n")
	writeTestFile(t, filepath.Join(directory, DefaultScriptsRoot, "shared.star"), "value = 1\n")
	writeTestFile(
		t,
		filepath.Join(directory, DefaultScriptsRoot, "workflow.star"),
		"load(\"shared.star\", \"value\")\nresult = value\n",
	)
	writeTestFile(t, filepath.Join(directory, DefaultScriptsRoot, "README.md"), "operator documentation\n")
	writeTestFile(t, filepath.Join(directory, repositoryManifestFilename), "schema_version: 1\n")
	if err := os.Symlink(
		filepath.Join(directory, DefaultScriptsRoot, "README.md"),
		filepath.Join(directory, DefaultScriptsRoot, "README-link"),
	); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	bundle, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
	if err != nil {
		t.Fatalf("LoadFromManifest() error = %v", err)
	}
	if got, want := scriptNames(bundle.Scripts), []string{"shared.star", "workflow.star"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("script names = %v, want %v", got, want)
	}
}

func TestLoadFromManifest_RequiresScriptsRoot(t *testing.T) {
	directory := t.TempDir()
	writeTestFile(t, filepath.Join(directory, ManifestFilename), "schema_version: 1\nscripts:\n  root: workflows\n")
	writeTestFile(t, filepath.Join(directory, "workflows", "workflow.star"), "RESULT = 1\n")
	writeTestFile(t, filepath.Join(directory, repositoryManifestFilename), "schema_version: 1\n")

	_, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
	if err == nil || !strings.Contains(err.Error(), `scripts.root must be "scripts"`) {
		t.Fatalf("LoadFromManifest() error = %v, want scripts root error", err)
	}
}

func TestLoadFromManifest_AddsReferencedSharedScripts(t *testing.T) {
	repository := t.TempDir()
	writeTestFile(t, filepath.Join(repository, repositoryManifestFilename), "schema_version: 1\n")
	writeTestFile(
		t,
		filepath.Join(repository, sharedScriptsDirectory, "shared_base.star"),
		"BASE = 1\n",
	)
	writeTestFile(
		t,
		filepath.Join(repository, sharedScriptsDirectory, "shared_library.star"),
		"load(\"shared_base.star\", \"BASE\")\nVALUE = BASE\n",
	)
	writeTestFile(
		t,
		filepath.Join(repository, sharedScriptsDirectory, "shared_unused.star"),
		"UNUSED = True\n",
	)
	bundleDirectory := filepath.Join(repository, "deployments", "test", "tenants", "tenant-a")
	writeTestFile(t, filepath.Join(bundleDirectory, ManifestFilename), "schema_version: 1\n")
	writeTestFile(
		t,
		filepath.Join(bundleDirectory, DefaultScriptsRoot, "workflow.star"),
		"load(\"shared_library.star\", \"VALUE\")\nRESULT = VALUE\n",
	)
	writeTestFile(t, filepath.Join(bundleDirectory, DefaultScriptsRoot, "plans", "shared_local.star"), "LOCAL = 1\n")

	bundle, err := LoadFromManifest(context.Background(), repository, filepath.Join(bundleDirectory, ManifestFilename))
	if err != nil {
		t.Fatalf("LoadFromManifest() error = %v", err)
	}
	if got, want := scriptNames(bundle.Scripts), []string{"plans/shared_local.star", "shared_base.star", "shared_library.star", "workflow.star"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("script names = %v, want %v", got, want)
	}
	for _, file := range bundle.Payload.Files {
		if !strings.HasPrefix(file.Path, DefaultScriptsRoot+"/") {
			t.Fatalf("payload path %q is outside %q", file.Path, DefaultScriptsRoot)
		}
	}
}

func TestLoadFromManifest_AllowsRepositoryWithoutSharedScripts(t *testing.T) {
	repository := t.TempDir()
	writeTestFile(t, filepath.Join(repository, repositoryManifestFilename), "schema_version: 1\n")
	bundleDirectory := filepath.Join(repository, "deployments", "test", "tenants", "tenant-a")
	writeTestFile(t, filepath.Join(bundleDirectory, ManifestFilename), "schema_version: 1\n")
	writeTestFile(t, filepath.Join(bundleDirectory, DefaultScriptsRoot, "workflow.star"), "RESULT = 1\n")

	bundle, err := LoadFromManifest(context.Background(), repository, filepath.Join(bundleDirectory, ManifestFilename))
	if err != nil {
		t.Fatalf("LoadFromManifest() error = %v", err)
	}
	if got, want := scriptNames(bundle.Scripts), []string{"workflow.star"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("script names = %v, want %v", got, want)
	}
}

func TestLoadFromManifest_ReadsOnlyTheGivenRepositoryRoot(t *testing.T) {
	repository := t.TempDir()
	bundleDirectory := filepath.Join(repository, "deployments", "test", "tenants", "tenant-a")
	writeTestFile(t, filepath.Join(bundleDirectory, repositoryManifestFilename), "schema_version: 1\n")
	writeTestFile(t, filepath.Join(bundleDirectory, sharedScriptsDirectory, "shared_value.star"), "VALUE = 1\n")
	writeTestFile(t, filepath.Join(repository, sharedScriptsDirectory, "shared_other.star"), "OTHER = 1\n")
	writeTestFile(t, filepath.Join(bundleDirectory, ManifestFilename), "schema_version: 1\n")
	writeTestFile(
		t,
		filepath.Join(bundleDirectory, DefaultScriptsRoot, "workflow.star"),
		"load(\"shared_value.star\", \"VALUE\")\nRESULT = VALUE\n",
	)

	_, err := LoadFromManifest(context.Background(), repository, filepath.Join(bundleDirectory, ManifestFilename))
	if err == nil || !strings.Contains(err.Error(), `missing shared script "shared_value.star"`) {
		t.Fatalf("LoadFromManifest() error = %v, want missing shared script", err)
	}
}

func TestCheckRepository_AcceptsStarFilesOnlyInTenantScripts(t *testing.T) {
	tenant := filepath.Join("deployments", "site", "tenants", "tenant-a")
	for _, test := range []struct {
		name  string
		file  string
		valid bool
	}{
		{name: "tenant script", file: filepath.Join(tenant, DefaultScriptsRoot, "workflow.star"), valid: true},
		{name: "other file in a scripts subfolder", file: filepath.Join(tenant, DefaultScriptsRoot, "docs", "README.md"), valid: true},
		{name: "root test", file: filepath.Join("tests", "workflow_test.star"), valid: true},
		{name: "scripts subfolder", file: filepath.Join(tenant, DefaultScriptsRoot, "lib", "network", "helper.star"), valid: true},
		{name: "tenant shared folder", file: filepath.Join(tenant, sharedScriptsDirectory, "shared_helper.star")},
		{name: "tenant folder", file: filepath.Join(tenant, "workflow.star")},
		{name: "deployment folder", file: filepath.Join("deployments", "site", "workflow.star")},
		{name: "deployments folder", file: filepath.Join("deployments", "workflow.star")},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := t.TempDir()
			writeTestFile(t, filepath.Join(repository, repositoryManifestFilename), "schema_version: 1\n")
			writeTestFile(t, filepath.Join(repository, test.file), "RESULT = 1\n")

			err := CheckRepository(repository)
			if test.valid && err != nil {
				t.Fatalf("CheckRepository() error = %v", err)
			}
			if !test.valid && (err == nil || !strings.Contains(err.Error(), "must be deployments/<deployment>/tenants/<tenant>/scripts/[<folder>/...]<script>.star")) {
				t.Fatalf("CheckRepository() error = %v, want misplaced script error", err)
			}
		})
	}
}

func TestLoadFromManifest_EnforcesSharedScriptBoundary(t *testing.T) {
	tests := []struct {
		name          string
		localName     string
		localContents string
		sharedName    string
		sharedContent string
		wantError     string
	}{
		{
			name:          "tenant reserves shared prefix",
			localName:     "shared_local.star",
			localContents: "VALUE = 1\n",
			sharedName:    "shared_library.star",
			sharedContent: "VALUE = 1\n",
			wantError:     "tenant script",
		},
		{
			name:          "tenant folder reserves shared prefix",
			localName:     "shared_utils/helpers.star",
			localContents: "VALUE = 1\n",
			sharedName:    "shared_library.star",
			sharedContent: "VALUE = 1\n",
			wantError:     "tenant script",
		},
		{
			name:          "shared scripts use shared prefix",
			localName:     "workflow.star",
			localContents: "VALUE = 1\n",
			sharedName:    "library.star",
			sharedContent: "VALUE = 1\n",
			wantError:     "must start with",
		},
		{
			name:          "shared script cannot load tenant script",
			localName:     "workflow.star",
			localContents: "load(\"shared_library.star\", \"VALUE\")\nVALUE = 1\n",
			sharedName:    "shared_library.star",
			sharedContent: "load(\"workflow.star\", \"VALUE\")\n",
			wantError:     "must not load tenant script",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repository := t.TempDir()
			writeTestFile(t, filepath.Join(repository, repositoryManifestFilename), "schema_version: 1\n")
			writeTestFile(t, filepath.Join(repository, sharedScriptsDirectory, tc.sharedName), tc.sharedContent)
			bundleDirectory := filepath.Join(repository, "deployments", "test", "tenants", "tenant-a")
			writeTestFile(t, filepath.Join(bundleDirectory, ManifestFilename), "schema_version: 1\n")
			writeTestFile(t, filepath.Join(bundleDirectory, DefaultScriptsRoot, tc.localName), tc.localContents)

			_, err := LoadFromManifest(context.Background(), repository, filepath.Join(bundleDirectory, ManifestFilename))
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("LoadFromManifest() error = %v, want error containing %q", err, tc.wantError)
			}
		})
	}
}

func TestLoadFromManifest_RejectsManifestSymlink(t *testing.T) {
	directory := t.TempDir()
	realManifest := filepath.Join(directory, "real.yaml")
	writeTestFile(t, realManifest, "schema_version: 1\n")
	manifestPath := filepath.Join(directory, ManifestFilename)
	if err := os.Symlink(realManifest, manifestPath); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	_, err := LoadFromManifest(context.Background(), directory, manifestPath)
	if err == nil || !strings.Contains(err.Error(), "must not be a symlink") {
		t.Fatalf("LoadFromManifest() error = %v, want manifest symlink error", err)
	}
}

func TestLoadFromManifest_RejectsScriptsRootSymlink(t *testing.T) {
	directory := t.TempDir()
	writeTestFile(t, filepath.Join(directory, ManifestFilename), "schema_version: 1\n")
	realRoot := filepath.Join(directory, "real-scripts")
	writeTestFile(t, filepath.Join(realRoot, "example.star"), "value = 1\n")
	if err := os.Symlink(realRoot, filepath.Join(directory, DefaultScriptsRoot)); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	_, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
	if err == nil || !strings.Contains(err.Error(), "must not be a symlink") {
		t.Fatalf("LoadFromManifest() error = %v, want root symlink error", err)
	}
}

func TestLoadFromManifest_RejectsSelectedScriptSymlink(t *testing.T) {
	directory := t.TempDir()
	writeTestFile(t, filepath.Join(directory, ManifestFilename), "schema_version: 1\n")
	writeTestFile(t, filepath.Join(directory, DefaultScriptsRoot, "example.star"), "value = 1\n")
	if err := os.Symlink(
		filepath.Join(directory, DefaultScriptsRoot, "example.star"),
		filepath.Join(directory, DefaultScriptsRoot, "alias.star"),
	); err != nil {
		t.Fatalf("Symlink() error = %v", err)
	}

	_, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
	if err == nil || !strings.Contains(err.Error(), "must not be a symlink") {
		t.Fatalf("LoadFromManifest() error = %v, want tree symlink error", err)
	}
}

func TestLoadFromManifest_RejectsMissingScriptsRoot(t *testing.T) {
	directory := t.TempDir()
	writeTestFile(t, filepath.Join(directory, ManifestFilename), "schema_version: 1\n")

	_, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
	if err == nil || !strings.Contains(err.Error(), "inspect scripts root") {
		t.Fatalf("LoadFromManifest() error = %v, want missing root error", err)
	}
}

func TestLoadFromManifest_RejectsOversizedFiles(t *testing.T) {
	t.Run("manifest", func(t *testing.T) {
		directory := t.TempDir()
		writeTestFile(
			t,
			filepath.Join(directory, ManifestFilename),
			strings.Repeat("#", maxManifestBytes+1),
		)

		_, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
		if err == nil || !strings.Contains(err.Error(), "exceeds 65536 bytes") {
			t.Fatalf("LoadFromManifest() error = %v, want manifest size error", err)
		}
	})

	t.Run("script", func(t *testing.T) {
		directory := t.TempDir()
		writeTestFile(t, filepath.Join(directory, ManifestFilename), "schema_version: 1\n")
		writeTestFile(
			t,
			filepath.Join(directory, DefaultScriptsRoot, "example.star"),
			strings.Repeat("a", MaxScriptBytes+1),
		)

		_, err := LoadFromManifest(context.Background(), directory, filepath.Join(directory, ManifestFilename))
		if err == nil || !strings.Contains(err.Error(), "exceeds 1048576 bytes") {
			t.Fatalf("LoadFromManifest() error = %v, want script size error", err)
		}
	})
}

func writeTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%q) error = %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
}
