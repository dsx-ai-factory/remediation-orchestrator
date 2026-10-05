// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

const ModuleName = "causalgraph"

type ModuleConfig struct {
	LLMCapability             string   `toml:"llm_capability"`
	CallPathDepth             int      `toml:"call_path_depth"`
	RoleCacheMinHits          int      `toml:"role_cache_min_hits"`
	ClassifyPromptTemplate    string   `toml:"classify_prompt_template"`
	LowSignalFunctions        []string `toml:"low_signal_functions"`
	LowSignalSubcommands      []string `toml:"low_signal_subcommands"`
	LowSignalFunctionPrefixes []string `toml:"low_signal_function_prefixes"`
}

func (mc ModuleConfig) Validate() error {
	if mc.ClassifyPromptTemplate != "" {
		if err := validateClassifyPromptTemplate(mc.ClassifyPromptTemplate); err != nil {
			return err
		}
	}

	for _, entries := range []struct {
		key    string
		values []string
	}{
		{key: "low_signal_functions", values: mc.LowSignalFunctions},
		{key: "low_signal_subcommands", values: mc.LowSignalSubcommands},
		{key: "low_signal_function_prefixes", values: mc.LowSignalFunctionPrefixes},
	} {
		if err := validatePruningEntries(entries.key, entries.values); err != nil {
			return err
		}
	}
	return nil
}

func validateClassifyPromptTemplate(template string) error {
	// The template is rendered by a bare Sprintf, so a template carrying
	// anything but the single target-list verb corrupts the payload sent to
	// the model at render time instead of failing here. %% is an escaped
	// literal percent rather than a verb, so it is removed first, using the
	// same leftmost non-overlapping scan Sprintf performs; what remains must
	// be one %s and nothing else.
	verbs := strings.ReplaceAll(template, "%%", "")
	if strings.Count(verbs, "%") != 1 || strings.Count(verbs, "%s") != 1 {
		return errors.New("classify_prompt_template must contain exactly one %s verb and no other format verb")
	}

	var missingRoles []string
	for _, role := range slices.Sorted(maps.Keys(validRoles)) {
		if !strings.Contains(template, role) {
			missingRoles = append(missingRoles, role)
		}
	}
	if len(missingRoles) > 0 {
		return fmt.Errorf("classify_prompt_template must name every supported role; missing %s", strings.Join(missingRoles, ", "))
	}

	var missingFields []string
	for _, field := range []string{`"calls"`, `"seq"`, `"role"`} {
		if !strings.Contains(template, field) {
			missingFields = append(missingFields, field)
		}
	}
	if len(missingFields) > 0 {
		return fmt.Errorf(
			"classify_prompt_template must describe the JSON response fields %s",
			strings.Join(missingFields, ", "),
		)
	}
	return nil
}

func validatePruningEntries(key string, values []string) error {
	for i, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return fmt.Errorf("%s[%d] must not be empty or whitespace-only", key, i)
		}
		if trimmed != value {
			return fmt.Errorf("%s[%d] must not have surrounding whitespace", key, i)
		}
	}
	return nil
}

// effectiveClassifyPromptTemplate and effectivePruningRules resolve the
// optional keys. They are deliberately not folded into WithDefaults: the list
// keys merge onto the defaults rather than replacing them, so what a caller
// needs is the resolved value, not a ModuleConfig that has been rewritten to
// contain it.
func (mc ModuleConfig) effectiveClassifyPromptTemplate() string {
	if mc.ClassifyPromptTemplate == "" {
		return classifyPrompt
	}
	return mc.ClassifyPromptTemplate
}

func (mc ModuleConfig) effectivePruningRules() pruningRules {
	return pruningRules{
		functions:   mergeLowSignalNames(defaultLowSignalFunctions, mc.LowSignalFunctions),
		subcommands: mergeLowSignalNames(defaultLowSignalSubcommands, mc.LowSignalSubcommands),
		prefixes:    mergeLowSignalPrefixes(defaultLowSignalFunctionPrefixes, mc.LowSignalFunctionPrefixes),
	}
}

func (mc ModuleConfig) WithDefaults() ModuleConfig {
	cfg := mc
	if cfg.LLMCapability == "" {
		cfg.LLMCapability = defaultLLMCapability
	}
	if cfg.CallPathDepth <= 0 {
		cfg.CallPathDepth = defaultCallPathDepth
	}
	if cfg.RoleCacheMinHits <= 0 {
		cfg.RoleCacheMinHits = defaultRoleCacheMinHits
	}
	return cfg
}

type Module struct {
	builder *Builder
}

func NewModule(config ModuleConfig, llmModule *llm.Module, dbPool *pgxpool.Pool, _ *slog.Logger) (*Module, error) {
	config = config.WithDefaults()
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("invalid causalgraph config: %w", err)
	}
	if llmModule == nil {
		return nil, fmt.Errorf("llm module is not configured")
	}

	store := newStore(dbPool)
	classifier := newClassifier(llmModule, config.LLMCapability,
		withClassifierCallPathDepth(config.CallPathDepth),
		withRoleCacheMinHits(config.RoleCacheMinHits),
		withClassifyPromptTemplate(config.effectiveClassifyPromptTemplate()),
	)
	return &Module{builder: newBuilder(
		store,
		classifier,
		withBuilderCallPathDepth(config.CallPathDepth),
		withBuilderPruningRules(config.effectivePruningRules()),
	)}, nil
}

func (m *Module) Builder() *Builder {
	return m.builder
}

func (m *Module) Doc() string {
	return "Build semantic causal graphs for workflow runs."
}

func (m *Module) ToStarDict(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{}
}
