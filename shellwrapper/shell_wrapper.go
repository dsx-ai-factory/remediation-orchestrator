// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package shellwrapper provides a Go library that wraps Go's exec package for
// executing shell commands in a mockable struct, allowing us to write integration
// tests for go code interacting with the os via the shell.
package shellwrapper

import (
	"bytes"
	"os/exec"
)

// ShellWrapper represents a wrapper for executing a shell command on the system
type ShellWrapper interface {
	// CaptureOutput executes the process represented by ShellWrapper and returns its output
	// Returns:
	//  - combined stdout/stderr result of the command
	//  - error code returned by the command
	//  - a go error object if the command was not able to be executed, otherwise nil
	CaptureOutput() ([]byte, int, error)

	// CaptureStdOut executes the process represented by SystemShellWrapper and returns its output
	// Returns:
	//   - stdout
	//   - stderr
	//   - error code returned by the command
	//   - a go error object if the command was not able to be executed, otherwise nil
	CaptureStdOut() ([]byte, []byte, int, error)
}

// SystemShellWrapper is an implementation of ShellWrapper that executes the
// specified command with the specified args on the system shell
type SystemShellWrapper struct {
	Command string
	Args    []string
}

// ErrorCode extracts the error code from the given error if the given error
// represents an error code.
//
// Parameters:
//   - err: An error, expected to be a exec.ExitError representing an error code
//
// Returns:
//   - the error code represented by err, if it represents an error code.  0 if
//     error is nil. -1 (an invalid error code) otherwise
func ErrorCode(err error) int {
	if err == nil {
		return 0
	}
	if exitError, ok := err.(*exec.ExitError); ok {
		return exitError.ExitCode()
	}
	return -1
}

// CaptureOutput executes the process represented by SystemShellWrapper and returns its output
// Returns:
//   - combined stdout/stderr result of the command (uses Cmd.CombinedOutput())
//   - error code returned by the command
//   - a go error object if the command was not able to be executed, otherwise nil
func (c SystemShellWrapper) CaptureOutput() ([]byte, int, error) {
	out, err := exec.Command(c.Command, c.Args...).CombinedOutput()
	code := ErrorCode(err)

	var errifnotrun error
	if code == -1 {
		errifnotrun = err
	}
	return out, code, errifnotrun
}

// CaptureStdOut executes the process represented by SystemShellWrapper and returns its output
// Returns:
//   - stdout
//   - stderr
//   - error code returned by the command
//   - a go error object if the command was not able to be executed, otherwise nil
func (c SystemShellWrapper) CaptureStdOut() ([]byte, []byte, int, error) {
	cmd := exec.Command(c.Command, c.Args...)

	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, err := cmd.Output()
	code := ErrorCode(err)

	var errifnotrun error
	if code == -1 {
		errifnotrun = err
	}
	return stdout, stderr.Bytes(), code, errifnotrun
}

type MockShellWrapper struct {
	Output    []byte
	ErrOutput []byte
	Code      int
	Err       error
}

func (m MockShellWrapper) CaptureOutput() ([]byte, int, error) {
	return m.Output, m.Code, m.Err
}

func (m MockShellWrapper) CaptureStdOut() ([]byte, []byte, int, error) {
	return m.Output, m.ErrOutput, m.Code, m.Err
}
