// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import "github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

// Attribute describes a field available on a typed struct value.
type Attribute struct {
	Name       string      `json:"name"`
	Type       string      `json:"type"`
	Attributes []Attribute `json:"attributes,omitempty"`
}

func ValueAttributes(value starlark.Value) []Attribute {
	typedValue, ok := value.(*structValue)
	if !ok {
		return nil
	}
	return attributesFromStruct(typedValue.contract, typedValue.attrs)
}

func attributesFromStruct(contract *structContract, values map[string]starlark.Value) []Attribute {
	attrs := make([]Attribute, 0, len(contract.attrNames))
	for _, attrName := range contract.attrNames {
		fieldContract := contract.fields[attrName]
		attrs = append(attrs, Attribute{
			Name:       attrName,
			Type:       fieldContract.String(),
			Attributes: attributesFromContract(fieldContract, values[attrName]),
		})
	}
	return attrs
}

func attributesFromContract(contract contract, value starlark.Value) []Attribute {
	switch c := contract.(type) {
	case *structContract:
		values := map[string]starlark.Value{}
		if typedValue, ok := value.(*structValue); ok {
			values = typedValue.attrs
		}
		return attributesFromStruct(c, values)
	case *optionalContract:
		return attributesFromContract(c.inner, value)
	default:
		return ValueAttributes(value)
	}
}
