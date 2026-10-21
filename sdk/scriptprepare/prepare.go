// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package scriptprepare stages tenant script bundles together with the scripts
// their templates generate, so they load without a source build.
package scriptprepare

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
)

const repositoryManifest = "maestro-repository.yaml"

// ValidManifest reports whether manifest is
// deployments/<deployment>/tenants/<tenant>/maestro.yaml.
func ValidManifest(manifest string) bool {
	return path.Base(manifest) == "maestro.yaml" && validDestination(path.Dir(manifest)+"/scripts")
}

// Changed returns the manifests whose bundles a change to the repository
// manifest, shared scripts, templates, configs, or template registry reaches.
// baseRegistry is the template registry before the change. When it is nil, a
// registry change reaches every manifest.
func Changed(ctx context.Context, root string, manifests, changed []string, baseRegistry []byte) (map[string]bool, error) {
	reached := map[string]bool{}
	var sources, shared []string
	var registryChanged bool
	for _, file := range changed {
		switch {
		case file == repositoryManifest || file == registryFile && baseRegistry == nil:
			for _, manifest := range manifests {
				reached[manifest] = true
			}
			return reached, nil
		case file == registryFile:
			registryChanged = true
			head, err := loadRegistry(root)
			if err != nil {
				return nil, err
			}
			base, err := parseRegistry(baseRegistry)
			if err != nil {
				return nil, fmt.Errorf("base %w", err)
			}
			before, after := base.generated(), head.generated()
			for _, manifest := range manifests {
				if !maps.Equal(before[path.Dir(manifest)], after[path.Dir(manifest)]) {
					reached[manifest] = true
				}
			}
		case strings.HasPrefix(file, "_shared/"):
			shared = append(shared, path.Base(file))
		case strings.HasPrefix(file, templatesDirectory+"/") || strings.HasPrefix(file, configsDirectory+"/"):
			sources = append(sources, file)
		}
	}
	// A registry change can break render without changing any tenant's scripts.
	if len(sources) > 0 || registryChanged {
		outputs, err := render(ctx, root, nil, nil)
		if err != nil {
			return nil, err
		}
		directories := map[string]bool{}
		for _, output := range outputs {
			if slices.ContainsFunc(output.sources, func(source string) bool { return slices.Contains(sources, source) }) {
				directories[path.Dir(path.Dir(output.path))] = true
			}
		}
		for _, manifest := range manifests {
			if directories[path.Dir(manifest)] {
				reached[manifest] = true
			}
		}
	}
	if len(shared) > 0 {
		stage, err := os.MkdirTemp("", "maestroctl-changed-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(stage)
		prepared := filepath.Join(stage, "repository")
		if err := Prepare(ctx, root, prepared, manifests, nil); err != nil {
			return nil, err
		}
		for _, manifest := range manifests {
			// A bundle that no longer loads, such as one whose shared script was
			// deleted, is reached so validation reports it.
			bundle, err := scriptbundle.LoadFromManifest(ctx, prepared, filepath.Join(prepared, filepath.FromSlash(manifest)))
			if err != nil || slices.ContainsFunc(bundle.Scripts, func(script scriptbundle.Script) bool { return slices.Contains(shared, path.Base(script.Path)) }) {
				reached[manifest] = true
			}
		}
	}
	// Cancellation also fails the loads above and must not read as broken bundles.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return reached, nil
}

// Prepare replaces output with the repository manifest, the shared scripts,
// each manifest's directory and its deployment.yaml, adding the generated
// scripts that belong to those directories. settings maps a template to
// assignments that override its configs. Without manifests nothing is
// rendered and output holds only the repository manifest. Output is only
// replaced once everything has been staged.
func Prepare(ctx context.Context, root, output string, manifests []string, settings map[string][]byte) (err error) {
	if info, statErr := os.Lstat(output); statErr == nil && info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("prepared output %s must not be a symlink", output)
	}
	stage, err := os.MkdirTemp(filepath.Dir(output), filepath.Base(output)+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(stage))
		}
	}()
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	if err := copyTree(root, repositoryManifest, stage); err != nil {
		return err
	}
	selected := map[string]bool{}
	for _, manifest := range manifests {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !ValidManifest(manifest) {
			return fmt.Errorf("manifest %q must be deployments/<deployment>/tenants/<tenant>/maestro.yaml", manifest)
		}
		info, err := LstatWithoutSymlinks(root, manifest)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("manifest %s must be a regular file", manifest)
		}
		if err := copyTree(root, path.Dir(manifest), stage); err != nil {
			return err
		}
		selected[path.Dir(manifest)] = true
		deploymentFile := path.Join(path.Dir(path.Dir(path.Dir(manifest))), "deployment.yaml")
		if err := copyTree(root, deploymentFile, stage); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if len(manifests) > 0 {
		outputs, err := render(ctx, root, selected, settings)
		if err != nil {
			return err
		}
		if err := copyTree(root, "_shared", stage); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for _, generated := range outputs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !selected[path.Dir(path.Dir(generated.path))] {
				continue
			}
			target := filepath.Join(stage, filepath.FromSlash(generated.path))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(target, generated.content, 0o644); err != nil {
				return err
			}
		}
	}
	if err := os.RemoveAll(output); err != nil {
		return err
	}
	return os.Rename(stage, output)
}

// copyTree copies the file or directory name from root to the same path in stage.
func copyTree(root, name, stage string) error {
	if _, err := LstatWithoutSymlinks(root, name); err != nil {
		return err
	}
	return filepath.WalkDir(filepath.Join(root, filepath.FromSlash(name)), func(source string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, source)
		if err != nil {
			return err
		}
		target := filepath.Join(stage, relative)
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, 0o755)
		case entry.Type()&fs.ModeSymlink != 0:
			return fmt.Errorf("source symlink is not supported: %s", filepath.ToSlash(relative))
		case !entry.Type().IsRegular():
			return fmt.Errorf("not a regular source file or directory: %s", filepath.ToSlash(relative))
		}
		content, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
}

// LstatWithoutSymlinks describes root/name after checking that neither it nor
// a parent below root is a symlink, which could reach outside the repository.
func LstatWithoutSymlinks(root, name string) (fs.FileInfo, error) {
	parts := strings.Split(name, "/")
	var info fs.FileInfo
	for i := range parts {
		prefix := path.Join(parts[:i+1]...)
		var err error
		if info, err = os.Lstat(filepath.Join(root, filepath.FromSlash(prefix))); err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("source symlink is not supported: %s", prefix)
		}
	}
	return info, nil
}
