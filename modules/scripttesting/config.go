// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package scripttesting registers the testing module, whose config and module
// live in sdk/scriptrt.
package scripttesting

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

// ModuleConfig is the [modules.testing] table. It aliases the scriptrt type
// because scriptrt builds the module and cannot import the modules registry.
type ModuleConfig = scriptrt.TestingModuleConfig
