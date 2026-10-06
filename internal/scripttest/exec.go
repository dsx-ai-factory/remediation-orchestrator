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
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// runProgram runs a local program in a fresh directory, so a test can run a program
// a script ships to its nodes against files the test seeds and reads back.
func (e *execution) runProgram(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("run programs inside test functions, not during module loading")
	}
	var argv *starlark.List
	var stdin string
	var env, files *starlark.Dict
	if err := starlark.UnpackArgs("test.exec", args, kwargs, "argv", &argv, "stdin?", &stdin, "env?", &env, "files?", &files); err != nil {
		return nil, err
	}
	var command []string
	for value := range argv.Elements() {
		arg, ok := starlark.AsString(value)
		if !ok {
			return nil, fmt.Errorf("test.exec: argv must be strings, got %s", value.Type())
		}
		command = append(command, arg)
	}
	if len(command) == 0 {
		return nil, errors.New("test.exec: argv is empty")
	}
	dir, err := os.MkdirTemp(e.Directory, "exec-*")
	if err != nil {
		return nil, fmt.Errorf("test.exec: %w", err)
	}
	if files != nil {
		for _, item := range files.Items() {
			name, nameOK := starlark.AsString(item[0])
			content, contentOK := starlark.AsString(item[1])
			if !nameOK || !contentOK || !filepath.IsLocal(name) {
				return nil, fmt.Errorf("test.exec: files must map relative paths to strings, got %s", item[0])
			}
			path := filepath.Join(dir, name)
			if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil, fmt.Errorf("test.exec: %w", err)
			}
			if err = os.WriteFile(path, []byte(content), 0o600); err != nil {
				return nil, fmt.Errorf("test.exec: %w", err)
			}
		}
	}
	cmd := exec.CommandContext(e.ctx, command[0], command[1:]...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = os.Environ()
	if env != nil {
		for _, item := range env.Items() {
			name, nameOK := starlark.AsString(item[0])
			value, valueOK := starlark.AsString(item[1])
			if !nameOK || !valueOK {
				return nil, errors.New("test.exec: env must map names to strings")
			}
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err = cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, fmt.Errorf("test.exec %s: %w", command[0], err)
		}
	}
	written := starlark.NewDict(0)
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || !entry.Type().IsRegular() {
			return walkErr
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		name, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return relErr
		}
		return written.SetKey(starlark.String(filepath.ToSlash(name)), starlark.String(content))
	})
	if err != nil {
		return nil, fmt.Errorf("test.exec: read files: %w", err)
	}
	return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"exit_code": starlark.MakeInt(cmd.ProcessState.ExitCode()), "stdout": starlark.String(stdout.String()),
		"stderr": starlark.String(stderr.String()), "files": written,
	}), nil
}
