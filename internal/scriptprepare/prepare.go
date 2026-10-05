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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const repositoryManifest = "maestro-repository.yaml"

// ValidManifest reports whether manifest is
// deployments/<deployment>/tenants/<tenant>/maestro.yaml.
func ValidManifest(manifest string) bool {
	return path.Base(manifest) == "maestro.yaml" && validDestination(path.Dir(manifest)+"/scripts")
}

// ReadForEveryTenant reports whether Prepare reads the repository path name for
// every tenant it prepares.
func ReadForEveryTenant(name string) bool {
	return name == repositoryManifest || name == registryFile ||
		strings.HasPrefix(name, "_shared/") ||
		strings.HasPrefix(name, templatesDirectory+"/") ||
		strings.HasPrefix(name, configsDirectory+"/")
}

// Prepare replaces output with the repository manifest, the shared scripts,
// each manifest's directory and its deployment.yaml, adding the generated
// scripts that belong to those directories. settings maps a template to
// assignments that override its configs. Without manifests nothing is
// rendered and output holds only the repository manifest. Output is only
// replaced once everything has been staged.
func Prepare(root, output string, manifests []string, settings map[string][]byte) (err error) {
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
		outputs, err := render(root, selected, settings)
		if err != nil {
			return err
		}
		if err := copyTree(root, "_shared", stage); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for _, generated := range outputs {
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
