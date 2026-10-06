// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

const defaultTimeout = 120 * time.Second

var fileOptions = &syntax.FileOptions{Set: true, Recursion: true}

type Case struct {
	File    string
	Name    string
	Timeout time.Duration
}

func (c Case) ID() string { return c.File + "::" + c.Name }

func repositoryRoot(root string) (string, error) {
	if root == "" {
		root = "."
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

// resolveFile checks the resolved target, not just its spelling, so helpers
// cannot load outside the repository through a symlink.
func resolveFile(root, name string) (string, error) {
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("expected repository-relative path: %q", name)
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes repository: %q", name)
	}
	return path, nil
}

func Discover(root string, paths []string, filter string, timeout time.Duration) ([]Case, error) {
	if timeout < 0 {
		return nil, errors.New("timeout must be positive")
	}
	root, err := repositoryRoot(root)
	if err != nil {
		return nil, err
	}
	pattern, err := regexp.Compile(filter)
	if err != nil {
		return nil, fmt.Errorf("test filter: %w", err)
	}
	if len(paths) == 0 {
		paths = []string{"tests"}
	}
	files := map[string]bool{}
	add := func(path string) error {
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		resolved, err := resolveFile(root, relative)
		if err != nil {
			return err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("not a regular test file: %s", relative)
		}
		relative, err = filepath.Rel(root, resolved)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(relative)] = true
		return nil
	}
	for _, selected := range paths {
		path, err := resolveFile(root, selected)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if filepath.Ext(path) != ".star" {
				return nil, fmt.Errorf("not a Starlark test: %s", selected)
			}
			if err := add(path); err != nil {
				return nil, err
			}
			continue
		}
		if err := filepath.WalkDir(path, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				if strings.HasPrefix(entry.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.Type()&os.ModeSymlink != 0 {
				relative, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				resolved, err := resolveFile(root, relative)
				if err != nil {
					return err
				}
				info, err := os.Stat(resolved)
				if err != nil {
					return err
				}
				if info.IsDir() {
					return fmt.Errorf("symlinked test directory is not supported: %s", relative)
				}
			}
			if strings.HasSuffix(entry.Name(), "_test.star") {
				return add(path)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	var cases []Case
	for file := range files {
		tree, err := fileOptions.Parse(filepath.Join(root, file), nil, 0)
		if err != nil {
			return nil, err
		}
		duration := defaultTimeout
		names := map[string]bool{}
		for _, stmt := range tree.Stmts {
			if assignment, ok := stmt.(*syntax.AssignStmt); ok {
				if name, ok := assignment.LHS.(*syntax.Ident); ok && name.Name == "TEST_TIMEOUT" {
					literal, ok := assignment.RHS.(*syntax.Literal)
					if !ok || literal.Token != syntax.STRING || assignment.Op != syntax.EQ {
						return nil, fmt.Errorf("%s: TEST_TIMEOUT must be a literal duration string", file)
					}
					duration, err = time.ParseDuration(literal.Value.(string))
					if err != nil || duration <= 0 {
						return nil, fmt.Errorf("%s: invalid TEST_TIMEOUT", file)
					}
				}
			}
			if definition, ok := stmt.(*syntax.DefStmt); ok && strings.HasPrefix(definition.Name.Name, "test_") {
				if len(definition.Params) != 0 {
					return nil, fmt.Errorf("%s: %s must have zero parameters", file, definition.Name.Name)
				}
				if names[definition.Name.Name] {
					return nil, fmt.Errorf("%s: duplicate test %s", file, definition.Name.Name)
				}
				names[definition.Name.Name] = true
			}
		}
		if timeout > 0 {
			duration = timeout
		}
		for name := range names {
			test := Case{File: file, Name: name, Timeout: duration}
			if pattern.MatchString(test.ID()) {
				cases = append(cases, test)
			}
		}
	}
	slices.SortFunc(cases, func(a, b Case) int { return strings.Compare(a.ID(), b.ID()) })
	if len(cases) == 0 {
		return nil, errors.New("no script tests selected")
	}
	return cases, nil
}
