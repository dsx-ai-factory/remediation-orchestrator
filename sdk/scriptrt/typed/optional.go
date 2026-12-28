// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type optionalContract struct {
	inner        contract
	defaultValue starlark.Value
}

func makeOptional(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("typed.optional: got %d positional arguments, want 1 contract", len(args))
	}
	inner, ok := args[0].(contract)
	if !ok {
		return nil, fmt.Errorf("typed.optional: expected typed contract, got %s", args[0].Type())
	}

	defaultValue := starlark.Value(starlark.None)
	for _, kwarg := range kwargs {
		name := string(kwarg[0].(starlark.String))
		if name != "default" {
			return nil, fmt.Errorf("typed.optional: unknown keyword argument %q", name)
		}
		defaultValue = kwarg[1]
	}

	if defaultValue != starlark.None {
		if err := inner.validate("typed.optional default", defaultValue); err != nil {
			return nil, err
		}
		defaultValue.Freeze()
	}

	return &optionalContract{inner: inner, defaultValue: defaultValue}, nil
}

func (c *optionalContract) String() string {
	if c.defaultValue == starlark.None {
		return fmt.Sprintf("typed.optional(%s)", c.inner.String())
	}
	return fmt.Sprintf("typed.optional(%s, default = %s)", c.inner.String(), c.defaultValue.String())
}

func (c *optionalContract) Type() string {
	return "typed.optional"
}

func (c *optionalContract) Freeze() {
	c.inner.Freeze()
	c.defaultValue.Freeze()
}

func (c *optionalContract) Truth() starlark.Bool {
	return starlark.True
}

func (c *optionalContract) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: typed.optional")
}

func (c *optionalContract) validate(name string, v starlark.Value) error {
	if v == starlark.None {
		return nil
	}
	return c.inner.validate(name, v)
}
