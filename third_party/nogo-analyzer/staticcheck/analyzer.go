// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package analyzer

import "github.com/dsx-ai-factory/remediation-orchestrator/third_party/nogo-analyzer/staticcheck/util"

var (
	// Value to be added during stamping
	name = "dummy value please replace using x_defs"

	// Exported analyzer to be consumed by rules_go's nogo
	Analyzer = util.FindAnalyzerByName(name)
)
