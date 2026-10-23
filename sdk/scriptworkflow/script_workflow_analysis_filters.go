// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptworkflow

var defaultAnalysisIgnoredFunctions = []string{
	"endswith",
	"items",
	"join",
	"keys",
	"lower",
	"replace",
	"setdefault",
	"split",
	"startswith",
	"strip",
	"upper",
	"values",
}

// DefaultAnalysisIgnoredFunctions returns helpers whose calls obscure workflow milestones.
func DefaultAnalysisIgnoredFunctions() []string {
	functions := make([]string, len(defaultAnalysisIgnoredFunctions))
	copy(functions, defaultAnalysisIgnoredFunctions)
	return functions
}

// WithDefaultAnalysisFilters applies the default script-indexer filter policy.
func WithDefaultAnalysisFilters() ReplayerOption {
	functions := make(map[string]bool, len(defaultAnalysisIgnoredFunctions))
	for _, name := range defaultAnalysisIgnoredFunctions {
		functions[name] = true
	}
	return WithAnalysisIgnoredFunctions(functions)
}
