// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modules

// FormField describes a single form input field for module onboarding.
type FormField struct {
	ID       string // HTML element ID
	JSONPath string // Dot-separated path in the module config JSON (e.g., "user", "teleport.identity_path")
	Label    string
	// Type is one of:
	//   - "text":      single-line text input, submitted as a JSON string.
	//   - "duration":  single-line text input intended for a Go duration string
	//                  (e.g. "5m", "1h30m"). Renders and submits as a JSON
	//                  string; the `duration` tag is exposed via
	//                  `data-field-type` so future client-side validation or
	//                  styling can target it. Backend modules still parse the
	//                  string with `time.ParseDuration`.
	//   - "number":    numeric input, submitted as a JSON number (int or float).
	//                  Empty or non-finite input is omitted so TOML defaults apply.
	//   - "checkbox":  boolean toggle, submitted as a JSON bool (omitted when unchecked).
	//   - "tristate":  select with Unset, Enabled and Disabled choices, submitted
	//                  as a JSON true or false. Unset omits the key so the
	//                  module's fallback applies (use for `*bool` config fields).
	//   - "text_list": single-line text input whose value is split on commas and
	//                  submitted as a JSON array of trimmed, non-empty strings
	//                  (suitable for `[]string` config fields). Empty input is
	//                  omitted entirely so TOML defaults apply.
	//   - "key_value_map": multi-line textarea, one `key = value` pair per line,
	//                  split on the first `=` only (so regex values containing
	//                  `=` survive). Submitted as a JSON object of trimmed
	//                  string keys to string values (suitable for
	//                  `map[string]string` config fields). Blank lines and
	//                  entries with an empty key are dropped; empty input is
	//                  omitted entirely so TOML defaults apply.
	Type string
	// Placeholder is the grey hint shown in an empty input. For a defaulted
	// field, set it to the module's default value so the operator sees the
	// default without it being submitted: leaving the field blank keeps the
	// default because the module applies it at load time. For an opt-in field,
	// use it as a format hint (e.g. "e.g. 0 2 * * *").
	Placeholder string
	HelpText    string
	// Required identifies fields that must be configured before the module can
	// be saved or checked. Fields with defaults and conditionally used fields
	// remain optional.
	Required bool
}

// FormRow groups fields that should be displayed side-by-side in a single row.
type FormRow struct {
	Fields []FormField
}

// FormFieldGroup groups related rows, optionally with a section label.
type FormFieldGroup struct {
	Label string
	Rows  []FormRow
}

// ModuleConfigDescriptor describes a module's onboarding form step.
// ModuleName is populated automatically by the registry from the registration key.
// Dependencies is populated automatically from the module's ModuleConfig if it
// implements DependencyDeclarer.
type ModuleConfigDescriptor struct {
	ModuleName   string
	DisplayName  string
	Description  string
	FieldGroups  []FormFieldGroup
	Dependencies []string
}
