// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type listContract struct {
	inner contract
}

func makeList(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("typed.list: got %d positional arguments, want 1 element contract", len(args))
	}
	if len(kwargs) != 0 {
		return nil, fmt.Errorf("typed.list: got %d keyword arguments, want none", len(kwargs))
	}
	inner, ok := args[0].(contract)
	if !ok {
		return nil, fmt.Errorf("typed.list: expected typed contract, got %s", args[0].Type())
	}
	return &listContract{inner: inner}, nil
}

func (c *listContract) String() string {
	return fmt.Sprintf("typed.list(%s)", c.inner.String())
}

func (c *listContract) Type() string {
	return "typed.list"
}

func (c *listContract) Freeze() {
	c.inner.Freeze()
}

func (c *listContract) Truth() starlark.Bool {
	return starlark.True
}

func (c *listContract) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: typed.list")
}

func (c *listContract) validate(name string, v starlark.Value) error {
	list, ok := v.(*starlark.List)
	if !ok {
		return fmt.Errorf("%s: expected %s, got %s", name, c.String(), v.Type())
	}
	iter := list.Iterate()
	defer iter.Done()

	var elem starlark.Value
	for i := 0; iter.Next(&elem); i++ {
		if err := c.inner.validate(fmt.Sprintf("%s[%d]", name, i), elem); err != nil {
			return err
		}
	}
	return nil
}
