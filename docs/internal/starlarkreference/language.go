// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package starlarkreference

import (
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func languageReference(specDocs SpecDocs) LanguageReference {
	constants, functions := universeSymbols(specDocs)
	ref := LanguageReference{
		Constants: constants,
		Functions: functions,
		Types: []LanguageType{
			languageType("bytes", "An immutable sequence of bytes.", starlark.Bytes("x").AttrNames(), specDocs.Methods["bytes"]),
			languageType("dict", "A mutable mapping from keys to values.", starlark.NewDict(0).AttrNames(), specDocs.Methods["dict"]),
			languageType("list", "A mutable ordered sequence.", starlark.NewList(nil).AttrNames(), specDocs.Methods["list"]),
			languageType("set", "A mutable collection of unique values.", starlark.NewSet(0).AttrNames(), specDocs.Methods["set"]),
			languageType("string", "An immutable sequence of Unicode code points.", starlark.String("x").AttrNames(), specDocs.Methods["string"]),
		},
	}

	slices.SortFunc(ref.Constants, compareLanguageSymbol)
	slices.SortFunc(ref.Functions, compareLanguageSymbol)
	slices.SortFunc(ref.Types, func(a, b LanguageType) int {
		return strings.Compare(a.Name, b.Name)
	})
	return ref
}

func universeSymbols(specDocs SpecDocs) ([]LanguageSymbol, []LanguageSymbol) {
	constants := []LanguageSymbol{}
	functions := []LanguageSymbol{}

	for _, name := range slices.Sorted(maps.Keys(starlark.Universe)) {
		value := starlark.Universe[name]
		symbol, ok := specDocs.Symbols[name]
		if !ok {
			symbol = languageSymbolFromUniverse(name, value)
		}
		if _, ok := value.(*starlark.Builtin); ok {
			functions = append(functions, symbol)
			continue
		}
		constants = append(constants, symbol)
	}

	return constants, functions
}

func languageSymbolFromUniverse(name string, value starlark.Value) LanguageSymbol {
	if _, ok := value.(*starlark.Builtin); ok {
		return languageFunction(name, name+"(...)", "No description is available yet.")
	}
	return languageConstant(name, value.Type(), "No description is available yet.")
}

func languageConstant(name string, typ string, doc string) LanguageSymbol {
	return LanguageSymbol{Name: name, Type: typ, Description: doc}
}

func languageFunction(name string, signature string, doc string) LanguageSymbol {
	return LanguageSymbol{Name: name, Type: "function", Signature: signature, Description: doc}
}

func languageMethod(name string, signature string, doc string) LanguageSymbol {
	return LanguageSymbol{Name: name, Type: "method", Signature: signature, Description: doc}
}

func languageType(name string, doc string, attrNames []string, docs map[string]LanguageSymbol) LanguageType {
	methods := make([]LanguageSymbol, 0, len(attrNames))
	for _, name := range attrNames {
		method, ok := docs[name]
		if !ok {
			method = languageMethod(name, name+"(...)", "No description is available yet.")
		}
		methods = append(methods, method)
	}
	slices.SortFunc(methods, compareLanguageSymbol)
	return LanguageType{Name: name, Description: doc, Methods: methods}
}

func compareLanguageSymbol(a, b LanguageSymbol) int {
	return strings.Compare(a.Name, b.Name)
}
