// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"fmt"
	"hash/fnv"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type primitive string

func (p primitive) String() string {
	return fmt.Sprintf("typed.%s", string(p))
}

func (p primitive) Type() string {
	return "typed.type"
}

func (p primitive) Freeze() {}

func (p primitive) Truth() starlark.Bool {
	return starlark.True
}

func (p primitive) Hash() (uint32, error) {
	h := fnv.New32a()
	if _, err := h.Write([]byte(p)); err != nil {
		return 0, err
	}
	return h.Sum32(), nil
}

func (p primitive) validate(name string, v starlark.Value) error {
	var ok bool
	switch p {
	case "any":
		return nil
	case "bool":
		_, ok = v.(starlark.Bool)
	case "float":
		_, ok = v.(starlark.Float)
	case "int":
		_, ok = v.(starlark.Int)
	case "str":
		_, ok = v.(starlark.String)
	default:
		return fmt.Errorf("unknown typed primitive %q", p)
	}
	if ok {
		return nil
	}
	return fmt.Errorf("%s: expected %s, got %s", name, p.String(), v.Type())
}
