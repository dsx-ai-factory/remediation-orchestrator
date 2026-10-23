// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package execartifacts names the node-local files one remote command
// execution leaves behind. It is a leaf package so the executor that writes
// the files and the modules that report their locations can share the shape
// without sharing each other's dependencies.
package execartifacts

// Artifacts identifies executor-owned node-local files that callers can
// inspect without copying their contents into workflow history.
type Artifacts struct {
	ExecutionDirectory string
	StdoutPath         string
	StderrPath         string
	ExitCodePath       string
}
