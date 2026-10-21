// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"fmt"
	"os"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

// functions returns the exact source of named top-level functions in a
// repository file, so a test can run them without the file's registrations.
func (e *execution) functions(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var file string
	var names *starlark.List
	if err := starlark.UnpackArgs("test.functions", args, kwargs, "path", &file, "names", &names); err != nil {
		return nil, err
	}
	path, err := resolveFile(e.Root, file)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	parsed, err := fileOptions.Parse(path, content, 0)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(content), "\n")
	definitions := map[string]string{}
	for _, statement := range parsed.Stmts {
		if definition, ok := statement.(*syntax.DefStmt); ok {
			start, end := definition.Span()
			definitions[definition.Name.Name] = strings.Join(lines[start.Line-1:end.Line], "\n")
		}
	}
	var sources []string
	for item := range names.Elements() {
		name, ok := starlark.AsString(item)
		if !ok {
			return nil, fmt.Errorf("test.functions: names must be strings, got %s", item.Type())
		}
		source, ok := definitions[name]
		if !ok {
			return nil, fmt.Errorf("test.functions: %s has no top-level function %s", file, name)
		}
		sources = append(sources, source)
	}
	return starlark.String(strings.Join(sources, "\n\n") + "\n"), nil
}
