// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"strings"
	"testing"
)

// parseLaunchArgsConfig: the base fields plus the optional UI metadata
// (group / choices / multi / multiline / placeholder) added for the
// grouped launch-args form.

func baseArg(overrides map[string]interface{}) map[string]interface{} {
	arg := map[string]interface{}{
		"name":    "test_arg",
		"type":    "string",
		"default": "value",
	}
	for k, v := range overrides {
		arg[k] = v
	}
	return arg
}

func TestParseLaunchArgsConfigOptionalFieldsOmittedAreZero(t *testing.T) {
	cfg, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(nil)})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	arg := cfg[0]
	if arg.Group != "" || arg.Choices != nil || arg.Multi || arg.Multiline || arg.Placeholder != "" {
		t.Fatalf("omitted UI fields must be zero-values, got %+v", arg)
	}
}

func TestParseLaunchArgsConfigMultilinePlaceholderRoundTrip(t *testing.T) {
	cfg, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(map[string]interface{}{
		"multiline":   true,
		"placeholder": "paste the contract here",
	})})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	arg := cfg[0]
	if !arg.Multiline || arg.Placeholder != "paste the contract here" {
		t.Fatalf("multiline/placeholder did not round-trip: %+v", arg)
	}
}

func TestParseLaunchArgsConfigUIMetadataRoundTrips(t *testing.T) {
	cfg, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(map[string]interface{}{
		"default": "a,c",
		"group":   "Tuning",
		"choices": []interface{}{"a", "b", "c"},
		"multi":   true,
	})})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	arg := cfg[0]
	if arg.Group != "Tuning" || len(arg.Choices) != 3 || !arg.Multi {
		t.Fatalf("UI fields did not round-trip: %+v", arg)
	}
}

func TestParseLaunchArgsConfigChoicesTrimmed(t *testing.T) {
	cfg, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(map[string]interface{}{
		"default": "a", // legal against the trimmed choice
		"choices": []interface{}{" a ", "b "},
	})})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg[0].Choices; len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("choices should be stored trimmed, got %+v", got)
	}
}

func TestParseLaunchArgsConfigUIMetadataValidation(t *testing.T) {
	cases := []struct {
		name      string
		overrides map[string]interface{}
		wantErr   string
	}{
		{"group must be string", map[string]interface{}{"group": 7}, "group"},
		{"choices must be list", map[string]interface{}{"choices": "a,b"}, "choices"},
		{"choices entries must be strings", map[string]interface{}{"choices": []interface{}{"a", 3}}, "choices"},
		{"choices must be unique", map[string]interface{}{"choices": []interface{}{"a", "a"}}, "duplicate"},
		{"choices must not contain a comma", map[string]interface{}{"choices": []interface{}{"a,b"}}, "comma"},
		{"choices requires type string", map[string]interface{}{"type": "number", "default": 1, "choices": []interface{}{"a"}}, "requires type string"},
		{"multi must be bool", map[string]interface{}{"multi": "yes"}, "multi"},
		{"multi requires choices", map[string]interface{}{"multi": true}, "requires choices"},
		{"single default must be a choice", map[string]interface{}{"default": "z", "choices": []interface{}{"a", "b"}}, "not in choices"},
		{"multi default tokens must be choices", map[string]interface{}{"default": "a,z", "choices": []interface{}{"a", "b"}, "multi": true}, "not in choices"},
		{"multiline must be bool", map[string]interface{}{"multiline": "yes"}, "multiline"},
		{"multiline requires type string", map[string]interface{}{"type": "number", "default": 1, "multiline": true}, "requires type string"},
		{"multiline is incompatible with choices", map[string]interface{}{"default": "a", "choices": []interface{}{"a", "b"}, "multiline": true}, "incompatible with choices"},
		{"placeholder must be string", map[string]interface{}{"placeholder": 7}, "placeholder"},
		{"placeholder not for boolean args", map[string]interface{}{"type": "boolean", "default": false, "placeholder": "hint"}, "not supported for boolean"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(tc.overrides)})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestParseLaunchArgsConfigChoicesDefaultsAcceptEmpty(t *testing.T) {
	// an empty default is legal for both shapes: single renders an (unset)
	// option, multi means none selected
	for _, multi := range []bool{false, true} {
		overrides := map[string]interface{}{
			"default": "",
			"choices": []interface{}{"a", "b"},
		}
		if multi {
			overrides["multi"] = true
		}
		if _, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(overrides)}); err != nil {
			t.Fatalf("empty default (multi=%v) should be legal: %v", multi, err)
		}
	}
}

func TestParseLaunchArgsConfigOrderHint(t *testing.T) {
	cfg, err := parseLaunchArgsConfig([]map[string]interface{}{
		baseArg(map[string]interface{}{"name": "a", "order": 2}),
		baseArg(map[string]interface{}{"name": "b"}),
		baseArg(map[string]interface{}{"name": "c", "order": float64(0)}),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg[0].Order == nil || *cfg[0].Order != 2 {
		t.Fatalf("int order did not round-trip: %+v", cfg[0])
	}
	if cfg[1].Order != nil {
		t.Fatalf("omitted order must stay nil (self-organize): %+v", cfg[1])
	}
	if cfg[2].Order == nil || *cfg[2].Order != 0 {
		t.Fatalf("order 0 must be a legal explicit hint: %+v", cfg[2])
	}
}

func TestLaunchArgDefinitionAttrsExposesUIFields(t *testing.T) {
	def := &LaunchArgDefinition{
		Name:        "test_arg",
		Type:        "string",
		Default:     "value",
		Multiline:   true,
		Placeholder: "hint",
	}
	attrs := def.Attrs()
	for _, key := range []string{"multiline", "placeholder"} {
		if _, ok := attrs[key]; !ok {
			t.Fatalf("Attrs() must expose %q", key)
		}
	}
}

func TestParseLaunchArgsConfigOrderValidation(t *testing.T) {
	for name, overrides := range map[string]map[string]interface{}{
		"non-integer": {"order": 1.5},
		"non-number":  {"order": "first"},
		"negative":    {"order": -1},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseLaunchArgsConfig([]map[string]interface{}{baseArg(overrides)})
			if err == nil || !strings.Contains(err.Error(), "order") {
				t.Fatalf("want order error, got %v", err)
			}
		})
	}
}
