// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type structContract struct {
	fields    map[string]contract
	attrNames []string
}

func makeStruct(thread *starlark.Thread, fn *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 0 {
		return nil, fmt.Errorf("typed.struct: got %d positional arguments, want keyword fields", len(args))
	}

	fields := make(map[string]contract, len(kwargs))
	attrNames := make([]string, 0, len(kwargs))
	for _, kwarg := range kwargs {
		fieldName := string(kwarg[0].(starlark.String))
		fieldContract, ok := kwarg[1].(contract)
		if !ok {
			return nil, fmt.Errorf("typed.struct: field %q must be a typed contract, got %s", fieldName, kwarg[1].Type())
		}
		fields[fieldName] = fieldContract
		attrNames = append(attrNames, fieldName)
	}
	slices.Sort(attrNames)

	return &structContract{fields: fields, attrNames: attrNames}, nil
}

func (c *structContract) String() string {
	return "typed.struct(...)"
}

func (c *structContract) Type() string {
	return "typed.struct"
}

func (c *structContract) Freeze() {
	for _, field := range c.fields {
		field.Freeze()
	}
}

func (c *structContract) Truth() starlark.Bool {
	return starlark.True
}

func (c *structContract) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: typed.struct")
}

func (c *structContract) Name() string {
	return "typed.struct"
}

func (c *structContract) CallInternal(thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) != 0 {
		return nil, fmt.Errorf("typed.struct: got %d positional arguments, want keyword fields", len(args))
	}

	values := make(map[string]starlark.Value, len(kwargs))
	for _, kwarg := range kwargs {
		fieldName := string(kwarg[0].(starlark.String))
		fieldContract, ok := c.fields[fieldName]
		if !ok {
			return nil, fmt.Errorf("typed.struct: unknown field %q", fieldName)
		}
		value := kwarg[1]
		if err := fieldContract.validate("typed.struct."+fieldName, value); err != nil {
			return nil, err
		}
		values[fieldName] = value
	}

	missing := []string{}
	for _, fieldName := range c.attrNames {
		if _, ok := values[fieldName]; !ok {
			if optional, ok := c.fields[fieldName].(*optionalContract); ok {
				values[fieldName] = optional.defaultValue
				continue
			}
			missing = append(missing, fieldName)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("typed.struct: missing required fields: %s", strings.Join(missing, ", "))
	}

	return &structValue{contract: c, attrs: values}, nil
}

func (c *structContract) validate(name string, v starlark.Value) error {
	structValue, ok := v.(*structValue)
	if !ok {
		return fmt.Errorf("%s: expected typed.struct, got %s", name, v.Type())
	}
	if structValue.contract != c {
		return fmt.Errorf("%s: expected matching typed.struct contract", name)
	}
	return nil
}

type structValue struct {
	contract *structContract
	attrs    map[string]starlark.Value
	frozen   bool
}

func (v *structValue) String() string {
	parts := make([]string, 0, len(v.contract.attrNames))
	for _, name := range v.contract.attrNames {
		parts = append(parts, fmt.Sprintf("%s = %s", name, v.attrs[name].String()))
	}
	return fmt.Sprintf("struct(%s)", strings.Join(parts, ", "))
}

func (v *structValue) Type() string {
	return "typed.struct"
}

func (v *structValue) Freeze() {
	if v.frozen {
		return
	}
	for _, value := range v.attrs {
		value.Freeze()
	}
	v.frozen = true
}

func (v *structValue) Truth() starlark.Bool {
	return starlark.True
}

func (v *structValue) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: typed.struct")
}

func (v *structValue) Attr(name string) (starlark.Value, error) {
	return v.attrs[name], nil
}

func (v *structValue) AttrNames() []string {
	return slices.Clone(v.contract.attrNames)
}
