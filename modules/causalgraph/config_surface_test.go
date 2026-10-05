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
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

// carrierNodeWithCommand returns a command-carrier node whose second argument
// is command, which is what cacheSubcommand normalizes into a subcommand.
func carrierNodeWithCommand(command string) *CallTreeNode {
	return &CallTreeNode{
		FunctionName:  "ssh.bash",
		CallEventData: json.RawMessage(`{"details":{"args":["alpha-host",` + mustJSONString(command) + `]}}`),
	}
}

func mustJSONString(s string) string {
	encoded, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func validCustomPromptTemplate(instruction string) string {
	return instruction + `
Use exactly these roles: TRIGGER, DIAGNOSIS, PRECHECK, ACTION, COLLECTION, PARSING, DECISION, FIX, VALIDATION, ESCALATION, POST_ESCALATION, TERMINAL, NOISE.
Respond with {"calls":[{"seq":1,"role":"TRIGGER"}]}.
%s`
}

func TestConfigSurfaceUnsetKeysResolveToDefaults(t *testing.T) {
	cfg := ModuleConfig{}.WithDefaults()
	if cfg.effectiveClassifyPromptTemplate() != classifyPrompt {
		t.Fatal("an unset classify_prompt_template did not resolve to the package default")
	}
	rules := cfg.effectivePruningRules()
	if !reflect.DeepEqual(rules.functions, defaultLowSignalFunctions) {
		t.Error("unset low_signal_functions did not resolve to the package defaults")
	}
	if !reflect.DeepEqual(rules.subcommands, defaultLowSignalSubcommands) {
		t.Error("unset low_signal_subcommands did not resolve to the package defaults")
	}
	if !reflect.DeepEqual(rules.prefixes, defaultLowSignalFunctionPrefixes) {
		t.Error("unset low_signal_function_prefixes did not resolve to the package defaults")
	}
}

func TestConfigSurfaceLowSignalListsMergeOntoTheDefaults(t *testing.T) {
	t.Run("a configured function name prunes and spends no depth level", func(t *testing.T) {
		rules := ModuleConfig{LowSignalFunctions: []string{"kappa_wrapper"}}.WithDefaults().effectivePruningRules()

		// Identical to the baseline set for a wrapper the defaults prune:
		// theta_leaf sits four frames below the root and is only reachable at
		// depth 3 because the pruned wrapper consumes no level.
		want := []string{"beta_check", "gamma_repair", "delta_verify", "zeta_inner", "eta_nested", "theta_leaf"}
		got := targetFunctionNames(selectTargetsWithDepth(syntheticPrunedDepthTree("kappa_wrapper"), defaultCallPathDepth, rules))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("targets with a configured wrapper = %v, want %v", got, want)
		}
	})

	t.Run("a configured subcommand prunes", func(t *testing.T) {
		rules := ModuleConfig{LowSignalSubcommands: []string{"alpha subcommand"}}.WithDefaults().effectivePruningRules()
		if !shouldPruneTarget(carrierNodeWithCommand("alpha subcommand"), rules) {
			t.Error("a configured low-signal subcommand was not pruned")
		}
		if shouldPruneTarget(carrierNodeWithCommand("beta subcommand"), rules) {
			t.Error("an unconfigured subcommand was pruned")
		}
	})

	t.Run("a configured function prefix prunes", func(t *testing.T) {
		rules := ModuleConfig{LowSignalFunctionPrefixes: []string{"omega."}}.WithDefaults().effectivePruningRules()
		if !lowSignalFunction("omega.collect", rules) {
			t.Error("a configured low-signal prefix did not prune")
		}
		if lowSignalFunction("omicron.collect", rules) {
			t.Error("an unconfigured prefix pruned")
		}
	})

	// The other direction, and the reason replace semantics were rejected: a
	// deployment that names one entry of its own must not lose the generic
	// pruning it never asked to switch off.
	t.Run("configuring entries leaves every default entry pruned", func(t *testing.T) {
		configured := ModuleConfig{
			LowSignalFunctions:        []string{"kappa_wrapper"},
			LowSignalSubcommands:      []string{"alpha subcommand"},
			LowSignalFunctionPrefixes: []string{"omega."},
		}.WithDefaults().effectivePruningRules()

		cases := []struct {
			name  string
			rules pruningRules
		}{
			{name: "with configured entries", rules: configured},
			// The predicates receive resolved values; they do not carry a second
			// layer of fallback behavior.
			{name: "with resolved defaults", rules: ModuleConfig{}.effectivePruningRules()},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				for name := range defaultLowSignalFunctions {
					if !lowSignalFunction(name, tc.rules) {
						t.Errorf("default low-signal function %q was not pruned", name)
					}
				}
				for name := range starlarkBuiltins {
					if !lowSignalFunction(name, tc.rules) {
						t.Errorf("Starlark builtin %q was not pruned", name)
					}
				}
				for _, prefix := range defaultLowSignalFunctionPrefixes {
					if !lowSignalFunction(prefix+"probe", tc.rules) {
						t.Errorf("a function under default prefix %q was not pruned", prefix)
					}
				}
				for subcommand := range defaultLowSignalSubcommands {
					if !shouldPruneTarget(carrierNodeWithCommand(subcommand), tc.rules) {
						t.Errorf("default low-signal subcommand %q was not pruned", subcommand)
					}
				}
			})
		}
	})
}

// TestConfigSurfaceNewModuleWiresTheConfigurationThrough closes the gap
// between "the configuration resolves" and "the module runs on what it
// resolved". Every other test here assembles the classifier and the builder by
// hand with the options NewModule is meant to pass, so deleting either option
// from NewModule leaves all of them green.
func TestConfigSurfaceNewModuleWiresTheConfigurationThrough(t *testing.T) {
	template := validCustomPromptTemplate("Classify these targets.")

	// A zero-value llm.Module satisfies NewModule's not-configured check
	// without opening a connection. Nothing below calls the model.
	module, err := NewModule(ModuleConfig{
		ClassifyPromptTemplate:    template,
		LowSignalFunctions:        []string{"omicron_bookkeeping"},
		LowSignalSubcommands:      []string{"alpha subcommand"},
		LowSignalFunctionPrefixes: []string{"omega."},
	}, &llm.Module{}, nil, nil)
	if err != nil {
		t.Fatalf("NewModule returned error: %v", err)
	}
	builder := module.Builder()
	if builder == nil || builder.classifier == nil {
		t.Fatal("NewModule returned a module without a builder and classifier")
	}

	if got := builder.classifier.effectivePromptTemplate(); got != template {
		t.Errorf("configured template did not reach the classifier: prompt template = %.40q, want %.40q", got, template)
	}

	rules := builder.pruning
	if !lowSignalFunction("omicron_bookkeeping", rules) {
		t.Error("configured low_signal_functions did not reach the builder")
	}
	if !shouldPruneTarget(carrierNodeWithCommand("alpha subcommand"), rules) {
		t.Error("configured low_signal_subcommands did not reach the builder")
	}
	if !lowSignalFunction("omega.collect", rules) {
		t.Error("configured low_signal_function_prefixes did not reach the builder")
	}

	otherTemplate := validCustomPromptTemplate("Review these calls.")
	otherModule, err := NewModule(ModuleConfig{
		ClassifyPromptTemplate:    otherTemplate,
		LowSignalFunctions:        []string{"pi_bookkeeping"},
		LowSignalSubcommands:      []string{"beta subcommand"},
		LowSignalFunctionPrefixes: []string{"sigma."},
	}, &llm.Module{}, nil, nil)
	if err != nil {
		t.Fatalf("NewModule for the second configuration returned error: %v", err)
	}
	otherBuilder := otherModule.Builder()
	otherRules := otherBuilder.pruning

	if got := otherBuilder.classifier.effectivePromptTemplate(); got != otherTemplate {
		t.Errorf("second builder prompt template = %.40q, want %.40q", got, otherTemplate)
	}
	if lowSignalFunction("pi_bookkeeping", rules) || lowSignalFunction("omicron_bookkeeping", otherRules) {
		t.Error("a configured low-signal function leaked between builders")
	}
	if shouldPruneTarget(carrierNodeWithCommand("beta subcommand"), rules) || shouldPruneTarget(carrierNodeWithCommand("alpha subcommand"), otherRules) {
		t.Error("a configured low-signal subcommand leaked between builders")
	}
	if lowSignalFunction("sigma.collect", rules) || lowSignalFunction("omega.collect", otherRules) {
		t.Error("a configured low-signal prefix leaked between builders")
	}
	defaults := ModuleConfig{}.effectivePruningRules()
	if lowSignalFunction("omicron_bookkeeping", defaults) || lowSignalFunction("pi_bookkeeping", defaults) {
		t.Error("constructing a module mutated the package defaults")
	}
}

// Empty prefixes match every function name, while empty names and subcommands
// hide configuration mistakes. Reject all three at construction instead of
// silently changing or ignoring the deployment's input.
func TestConfigSurfaceValidateLowSignalEntries(t *testing.T) {
	tests := []struct {
		name    string
		config  ModuleConfig
		wantErr string
	}{
		{
			name:    "empty function",
			config:  ModuleConfig{LowSignalFunctions: []string{""}},
			wantErr: "low_signal_functions[0] must not be empty or whitespace-only",
		},
		{
			name:    "whitespace-only subcommand",
			config:  ModuleConfig{LowSignalSubcommands: []string{" \t"}},
			wantErr: "low_signal_subcommands[0] must not be empty or whitespace-only",
		},
		{
			name:    "empty prefix",
			config:  ModuleConfig{LowSignalFunctionPrefixes: []string{""}},
			wantErr: "low_signal_function_prefixes[0] must not be empty or whitespace-only",
		},
		{
			name:    "function with surrounding whitespace",
			config:  ModuleConfig{LowSignalFunctions: []string{" alpha_helper"}},
			wantErr: "low_signal_functions[0] must not have surrounding whitespace",
		},
		{
			name:    "subcommand with surrounding whitespace",
			config:  ModuleConfig{LowSignalSubcommands: []string{"alpha command "}},
			wantErr: "low_signal_subcommands[0] must not have surrounding whitespace",
		},
		{
			name:    "prefix with surrounding whitespace",
			config:  ModuleConfig{LowSignalFunctionPrefixes: []string{" omega."}},
			wantErr: "low_signal_function_prefixes[0] must not have surrounding whitespace",
		},
		{
			name: "valid entries",
			config: ModuleConfig{
				LowSignalFunctions:        []string{"alpha_helper"},
				LowSignalSubcommands:      []string{"alpha command"},
				LowSignalFunctionPrefixes: []string{"omega."},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.config.Validate()
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != test.wantErr {
				t.Fatalf("Validate() = %v, want %q", err, test.wantErr)
			}
		})
	}

	const wantMessage = "low_signal_function_prefixes[0] must not be empty or whitespace-only"
	_, err := NewModule(ModuleConfig{LowSignalFunctionPrefixes: []string{""}}, nil, nil, nil)
	if err == nil || err.Error() != "invalid causalgraph config: "+wantMessage {
		t.Errorf("NewModule(empty prefix) error = %v, want the wrapped validation error", err)
	}
}

func TestConfigSurfaceValidateClassifyPromptTemplate(t *testing.T) {
	cases := []struct {
		name     string
		template string
		wantErr  bool
	}{
		{name: "unset stays valid and resolves to the default"},
		{name: "accepts exactly one target-list verb", template: validCustomPromptTemplate("Classify these targets.")},
		// An escaped literal percent is not a verb and Sprintf renders it
		// correctly, so a template describing a percentage stays valid.
		{name: "accepts an escaped literal percent beside the verb", template: validCustomPromptTemplate("If more than 50%% of calls fail, review them.")},
		{name: "rejects zero verbs", template: "classify these targets", wantErr: true},
		{name: "rejects two verbs", template: "classify %s and also %s", wantErr: true},
		{name: "rejects a verb that is not %s", template: "classify these targets:\n%d", wantErr: true},
		// The only input that separates the other-verb clause from the
		// %s-count clause: one target-list verb plus a second verb of a
		// different kind, which Sprintf would fill with a missing argument.
		{name: "rejects the target-list verb plus another verb", template: "classify targets %s and %d", wantErr: true},
		// Escaping does not launder a real verb: Sprintf renders %%s as a
		// literal, leaving the target list nowhere to go.
		{name: "rejects an escaped verb with no real one", template: "classify these targets:\n%%s", wantErr: true},
	}

	const wantMessage = "classify_prompt_template must contain exactly one %s verb and no other format verb"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ModuleConfig{ClassifyPromptTemplate: tc.template}
			err := cfg.Validate()
			switch {
			case tc.wantErr && err == nil:
				t.Fatalf("Validate() = nil, want the malformed-template error")
			case tc.wantErr:
				if err.Error() != wantMessage {
					t.Fatalf("Validate() = %q, want %q", err, wantMessage)
				}
				return
			case err != nil:
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if err := cfg.WithDefaults().Validate(); err != nil {
				t.Fatalf("WithDefaults().Validate() = %v, want nil", err)
			}
		})
	}

	t.Run("rejects a missing supported role", func(t *testing.T) {
		template := strings.Replace(validCustomPromptTemplate("Classify these targets."), "POST_ESCALATION, ", "", 1)
		err := ModuleConfig{ClassifyPromptTemplate: template}.Validate()
		const want = "classify_prompt_template must name every supported role; missing POST_ESCALATION"
		if err == nil || err.Error() != want {
			t.Fatalf("Validate() = %v, want %q", err, want)
		}
	})

	t.Run("rejects a missing response field", func(t *testing.T) {
		template := strings.Replace(validCustomPromptTemplate("Classify these targets."), `"calls"`, `"items"`, 1)
		err := ModuleConfig{ClassifyPromptTemplate: template}.Validate()
		const want = `classify_prompt_template must describe the JSON response fields "calls"`
		if err == nil || err.Error() != want {
			t.Fatalf("Validate() = %v, want %q", err, want)
		}
	})

	// The rejection has to land at construction. renderPrompt is a bare
	// Sprintf, so a template that reaches it malformed sends the model an
	// empty or corrupted task list and reports nothing.
	_, err := NewModule(ModuleConfig{ClassifyPromptTemplate: "classify these targets"}, nil, nil, nil)
	if err == nil || err.Error() != "invalid causalgraph config: "+wantMessage {
		t.Errorf("NewModule(malformed template) error = %v, want the wrapped validation error", err)
	}
}

func TestConfigSurfaceConfiguredTemplateReachesTheRenderedPrompt(t *testing.T) {
	template := validCustomPromptTemplate("Classify these targets.")
	classifier := newClassifier(nil, "standard", withClassifyPromptTemplate(template))

	prompt := buildPromptWithOptions([]*CallTreeNode{{FunctionName: "beta_check", CallSeqID: 1}}, classifier.promptOptions())
	if !strings.HasPrefix(prompt, "Classify these targets.\n") || !strings.HasSuffix(strings.TrimSpace(prompt), "]") {
		t.Errorf("rendered prompt = %.60q, want the configured template followed by the target list", prompt)
	}
	if strings.Contains(prompt, "ROLES (use exactly these values):") {
		t.Error("rendered prompt still carries the default template")
	}
}
