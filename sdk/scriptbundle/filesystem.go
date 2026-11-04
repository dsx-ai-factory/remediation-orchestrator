// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptbundle

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/bmatcuk/doublestar/v4"
	"gopkg.in/yaml.v3"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const (
	repositoryManifestFilename = "maestro-repository.yaml"
	sharedScriptsDirectory     = "_shared"
	sharedScriptPrefix         = "shared_"
)

type repositoryManifest struct {
	SchemaVersion int `yaml:"schema_version"`
}

// LoadFromManifest reads an operator-authored manifest and its complete script
// tree after exclusions, adding the shared scripts it loads from the repository at
// repositoryRoot, which callers check once with CheckRepository. It rejects
// selected scripts that are symlinks or non-regular files before
// source-neutral validation.
func LoadFromManifest(ctx context.Context, repositoryRoot, manifestPath string) (*Bundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	manifestInfo, err := os.Lstat(manifestPath)
	if err != nil {
		return nil, fmt.Errorf("inspect manifest %q: %w", manifestPath, err)
	}
	if manifestInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("manifest %q must not be a symlink", manifestPath)
	}
	if !manifestInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("manifest %q must be a regular file", manifestPath)
	}

	manifestContents, err := readFileLimited(manifestPath, maxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("read manifest %q: %w", manifestPath, err)
	}
	manifest, err := ParseManifest(manifestContents)
	if err != nil {
		return nil, fmt.Errorf("parse manifest %q: %w", manifestPath, err)
	}
	if manifest.Scripts.Root != DefaultScriptsRoot {
		return nil, fmt.Errorf("manifest %q scripts.root must be %q", manifestPath, DefaultScriptsRoot)
	}

	baseDirectory := filepath.Dir(manifestPath)
	rootPath := filepath.Join(baseDirectory, filepath.FromSlash(manifest.Scripts.Root))
	files, err := readScriptTree(ctx, baseDirectory, rootPath, manifest.Scripts.Exclude)
	if err != nil {
		return nil, err
	}
	files, err = addRepositorySharedScripts(ctx, repositoryRoot, manifest, files)
	if err != nil {
		return nil, err
	}

	manifest.Scripts.Exclude = nil
	return Validate(ctx, ScriptBundlePayload{
		SchemaVersion: PayloadSchemaVersion,
		Manifest:      manifest,
		Files:         files,
	})
}

func addRepositorySharedScripts(
	ctx context.Context,
	repositoryRoot string,
	manifest ScriptBundleManifest,
	localFiles []ScriptBundleFile,
) ([]ScriptBundleFile, error) {
	sharedFiles, err := readScriptTree(
		ctx,
		repositoryRoot,
		filepath.Join(repositoryRoot, sharedScriptsDirectory),
		nil,
	)
	if errors.Is(err, os.ErrNotExist) {
		return localFiles, nil
	}
	if err != nil {
		return nil, err
	}

	sharedByName := make(map[string]ScriptBundleFile, len(sharedFiles))
	for _, file := range sharedFiles {
		name := path.Base(file.Path)
		if !strings.HasPrefix(name, sharedScriptPrefix) {
			return nil, fmt.Errorf("shared script %q must start with %q", file.Path, sharedScriptPrefix)
		}
		if _, exists := sharedByName[name]; exists {
			return nil, fmt.Errorf("duplicate shared script name %q", name)
		}
		sharedByName[name] = file
	}

	selected := make(map[string]struct{})
	visiting := make(map[string]struct{})
	var materialized []ScriptBundleFile
	var addShared func(string) error
	addShared = func(name string) error {
		if _, exists := selected[name]; exists {
			return nil
		}
		if _, exists := visiting[name]; exists {
			return fmt.Errorf("shared script load() graph contains a cycle at %q", name)
		}
		file, exists := sharedByName[name]
		if !exists {
			return fmt.Errorf("missing shared script %q", name)
		}

		visiting[name] = struct{}{}
		loads, extractErr := scriptrt.ExtractLoadScriptNames(name, file.Content)
		if extractErr != nil {
			return fmt.Errorf("shared script %q is invalid: %w", name, extractErr)
		}
		for _, dependency := range loads {
			if !strings.HasPrefix(dependency, sharedScriptPrefix) {
				return fmt.Errorf("shared script %q must not load tenant script %q", name, dependency)
			}
			if dependencyErr := addShared(dependency); dependencyErr != nil {
				return dependencyErr
			}
		}
		delete(visiting, name)
		selected[name] = struct{}{}
		materialized = append(materialized, ScriptBundleFile{
			Path:    path.Join(manifest.Scripts.Root, name),
			Content: file.Content,
		})
		return nil
	}

	for _, file := range localFiles {
		name := strings.TrimPrefix(file.Path, manifest.Scripts.Root+"/")
		if strings.HasPrefix(name, sharedScriptPrefix) {
			return nil, fmt.Errorf("tenant script %q must not start with %q", file.Path, sharedScriptPrefix)
		}
		loads, extractErr := scriptrt.ExtractLoadScriptNames(name, file.Content)
		if extractErr != nil {
			return nil, fmt.Errorf("script %q is invalid: %w", name, extractErr)
		}
		for _, dependency := range loads {
			if strings.HasPrefix(dependency, sharedScriptPrefix) {
				if dependencyErr := addShared(dependency); dependencyErr != nil {
					return nil, fmt.Errorf("resolve shared scripts for %q: %w", name, dependencyErr)
				}
			}
		}
	}

	return append(localFiles, materialized...), nil
}

// CheckRepository requires a valid maestro-repository.yaml directly in root and
// every .star file under deployments/ in a tenant's scripts folder.
func CheckRepository(root string) error {
	manifestPath := filepath.Join(root, repositoryManifestFilename)
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return fmt.Errorf("inspect repository manifest %q: %w", manifestPath, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("repository manifest %q must be a regular file", manifestPath)
	}
	contents, err := readFileLimited(manifestPath, maxManifestBytes)
	if err != nil {
		return fmt.Errorf("read repository manifest %q: %w", manifestPath, err)
	}
	if err = parseRepositoryManifest(contents); err != nil {
		return fmt.Errorf("parse repository manifest %q: %w", manifestPath, err)
	}
	err = filepath.WalkDir(filepath.Join(root, "deployments"), func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || !strings.HasSuffix(entry.Name(), ".star") {
			return walkErr
		}
		relative, relativeErr := filepath.Rel(root, current)
		if relativeErr != nil {
			return relativeErr
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) < 6 || parts[2] != "tenants" || parts[4] != DefaultScriptsRoot {
			return fmt.Errorf(
				"script %q must be deployments/<deployment>/tenants/<tenant>/%s/[<folder>/...]<script>.star",
				filepath.ToSlash(relative),
				DefaultScriptsRoot,
			)
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func parseRepositoryManifest(contents []byte) error {
	if !utf8.Valid(contents) {
		return errors.New("repository manifest must be valid UTF-8")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	decoder.KnownFields(true)
	var manifest repositoryManifest
	if err := decoder.Decode(&manifest); err != nil {
		return fmt.Errorf("decode repository manifest: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("repository manifest must contain exactly one YAML document")
		}
		return fmt.Errorf("decode trailing repository manifest content: %w", err)
	}
	if manifest.SchemaVersion != 1 {
		return fmt.Errorf("unsupported repository schema_version %d; expected 1", manifest.SchemaVersion)
	}
	return nil
}

func readScriptTree(ctx context.Context, baseDirectory, rootPath string, exclusions []string) ([]ScriptBundleFile, error) {
	rootInfo, err := os.Lstat(rootPath)
	if err != nil {
		return nil, fmt.Errorf("inspect scripts root %q: %w", rootPath, err)
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("scripts root %q must not be a symlink", rootPath)
	}
	if !rootInfo.IsDir() {
		return nil, fmt.Errorf("scripts root %q must be a directory", rootPath)
	}

	var files []ScriptBundleFile
	totalScriptBytes := 0
	err = filepath.WalkDir(rootPath, func(currentPath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}

		if currentPath != rootPath {
			relative, relativeErr := filepath.Rel(rootPath, currentPath)
			if relativeErr != nil {
				return relativeErr
			}
			if slices.ContainsFunc(exclusions, func(pattern string) bool {
				return doublestar.MatchUnvalidated(pattern, filepath.ToSlash(relative))
			}) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if entry.IsDir() {
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".star") {
			return nil
		}
		if len(files) >= MaxScriptCount {
			return fmt.Errorf("bundle exceeds %d scripts", MaxScriptCount)
		}

		info, infoErr := entry.Info()
		if infoErr != nil {
			return fmt.Errorf("inspect bundle path %q: %w", currentPath, infoErr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("script %q must not be a symlink", currentPath)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("script %q must be a regular file", currentPath)
		}
		if info.Size() > int64(MaxScriptBytes) {
			return fmt.Errorf("script %q exceeds %d bytes", currentPath, MaxScriptBytes)
		}

		relativePath, relativeErr := filepath.Rel(baseDirectory, currentPath)
		if relativeErr != nil {
			return fmt.Errorf("make script path relative to manifest: %w", relativeErr)
		}
		relativePath = filepath.ToSlash(relativePath)
		if len(relativePath) > maxPathBytes {
			return fmt.Errorf("script path %q exceeds %d bytes", relativePath, maxPathBytes)
		}

		content, readErr := readFileLimited(currentPath, MaxScriptBytes)
		if readErr != nil {
			return fmt.Errorf("read script %q: %w", currentPath, readErr)
		}
		if len(content) > MaxBundleScriptBytes-totalScriptBytes {
			return fmt.Errorf("bundle script content exceeds %d bytes", MaxBundleScriptBytes)
		}
		totalScriptBytes += len(content)
		files = append(files, ScriptBundleFile{
			Path:    relativePath,
			Content: string(content),
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read scripts root %q: %w", rootPath, err)
	}
	return files, nil
}

func readFileLimited(filePath string, maxBytes int) ([]byte, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	contents, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(contents) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return contents, nil
}
