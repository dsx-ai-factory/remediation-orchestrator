// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
