// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package shellwrapper

// ErrorWithExitCode is a struct that represents a custom error type that wraps an "error",
// along with an explicit exit code to pass over to the OS
type ErrorWithExitCode struct {
	wrappedErr error
	exitCode   int
}

// Error implements the "error" interface for type "ErrorWithExitCode",
// and returns the wrapped "error"
func (e *ErrorWithExitCode) Error() string {
	return e.wrappedErr.Error()
}

// ExitCode returns the exit code for type "ErrorWithExitCode"
func (e *ErrorWithExitCode) ExitCode() int {
	return e.exitCode
}

// Unwrap returns the wrapped error for type "ErrorWithExitCode"
func (e *ErrorWithExitCode) Unwrap() error {
	return e.wrappedErr
}

// NewErr creates a new object of type "ErrorWithExitCode",
// and returns its pointer
func NewErr(exitCode int, err error) *ErrorWithExitCode {
	return &ErrorWithExitCode{
		wrappedErr: err,
		exitCode:   exitCode,
	}
}
