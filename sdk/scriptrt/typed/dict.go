// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type dictContract struct {
	key   contract
	value contract
}

func makeDict(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 2 {
		return nil, fmt.Errorf("typed.dict: got %d positional arguments, want key and value contracts", len(args))
	}
	if len(kwargs) != 0 {
		return nil, fmt.Errorf("typed.dict: got %d keyword arguments, want none", len(kwargs))
	}
	key, ok := args[0].(contract)
	if !ok {
		return nil, fmt.Errorf("typed.dict: key must be a typed contract, got %s", args[0].Type())
	}
	value, ok := args[1].(contract)
	if !ok {
		return nil, fmt.Errorf("typed.dict: value must be a typed contract, got %s", args[1].Type())
	}
	return &dictContract{key: key, value: value}, nil
}

func (c *dictContract) String() string {
	return fmt.Sprintf("typed.dict(%s, %s)", c.key.String(), c.value.String())
}

func (c *dictContract) Type() string {
	return "typed.dict"
}

func (c *dictContract) Freeze() {
	c.key.Freeze()
	c.value.Freeze()
}

func (c *dictContract) Truth() starlark.Bool {
	return starlark.True
}

func (c *dictContract) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: typed.dict")
}

func (c *dictContract) validate(name string, v starlark.Value) error {
	dict, ok := v.(*starlark.Dict)
	if !ok {
		return fmt.Errorf("%s: expected %s, got %s", name, c.String(), v.Type())
	}
	for _, item := range dict.Items() {
		key := item[0]
		if err := c.key.validate(name+" key", key); err != nil {
			return err
		}
		if err := c.value.validate(fmt.Sprintf("%s[%s]", name, key.String()), item[1]); err != nil {
			return err
		}
	}
	return nil
}
