// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

type contract interface {
	starlark.Value
	validate(name string, v starlark.Value) error
}

// Module is the Starlark module installed by scriptrt.
var Module = &starlarkstruct.Module{
	Name: "typed",
	Members: starlark.StringDict{
		"any":      primitive("any"),
		"bool":     primitive("bool"),
		"dict":     starlark.NewBuiltin("typed.dict", makeDict),
		"float":    primitive("float"),
		"int":      primitive("int"),
		"list":     starlark.NewBuiltin("typed.list", makeList),
		"optional": starlark.NewBuiltin("typed.optional", makeOptional),
		"str":      primitive("str"),
		"struct":   starlark.NewBuiltin("typed.struct", makeStruct),
	},
}
