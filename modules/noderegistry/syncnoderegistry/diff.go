// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package syncnoderegistry

import (
	"cmp"
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

type (
	CollectionDiff[K cmp.Ordered] struct {
		KeysAdded    []K
		KeysRemoved  []K
		ItemsChanged map[K]diffType
		Errors       []error
	}
	ValueDiff[V cmp.Ordered] struct {
		BaseValue V
		NewValue  V
	}

	// diffType essentially represents (CollectionDiff | ValueDiff).
	//
	// Fun fact: What do you think gets printed when the following is run?
	//     func newNilCollectionDiff() *CollectionDiff[string] {
	//       return nil
	//     }
	//     func isNilDiff(diff diffType) bool {
	//       return diff == nil
	//     }
	//     fmt.Println(isNilDiff(newNilCollectionDiff()))
	//
	// If you guessed "false", you're correct! In short, the value of "c" is
	// "nil" with type "*CollectionDiff[string]", which is different from "nil"
	// with type "diffType" (which is the "nil" inside isNilDiff). This link
	// describes this unexpected behavior: https://go.dev/doc/faq#nil_error
	//
	// The diffing logic implemented in this file depends on defining a nil
	// "diff" to mean "no difference", but because a "diff" can either be a
	// collection or value type, the "diffType" interface is used approxmiate
	// a union type of the two, by making the two types implement the "diffType"
	// interface.
	//
	// Naively, if we have two things we want to compare, we might check if they
	// are equal by:
	//     var diff diffType
	//     var err error
	//     diff, err = diffThings(baseThing, newThing)
	//     if diff != nil {
	//       // logic for when baseThing and newThing are different
	//     } else {
	//       // logic for when baseThing and newThing are the same
	//     }
	//
	// However, this may not work as expected because there are 3 "nil" values
	// to consider:
	// 1. nil with type "*CollectionDiff[K]"
	// 2. nil with type "*ValueDiff[V]"
	// 3. nil with type "diffType"
	//
	// Let's say that diffThings returned (*ValueDiff[Foo])(nil). By returning
	// nil, the intent of diffThings is to indicate that baseThing and newThing
	// are the same. However, when we check if diff != nil, it's actually true,
	// due to the "nil" being checked against is conceptually (diffType)(nil).
	// From that, the code above would incorrectly run the "baseThing and
	// newThing are different" branch.
	//
	// To fix this without reflection, we need to be able to also check if the
	// diff value is nil when treated as a concrete pointer type. Interestingly,
	// we can call methods on nil pointers to structs (which is by design), so
	// we can define the "isNotNilDiff" method, where their seemingly redundant
	// implementation is what allows us to check if a diffType variable is
	// actually nil.
	//
	// Conveniently, in order for diffType to act as a pseudo-union-type, there
	// needs to be _some_ method for the concrete diffType types to implement.
	// We can use isNotNilDiff as that method.
	//
	// Revisiting the code earlier, it's tempting to rewrite it as:
	//     var diff diffType
	//     var err error
	//     diff, err = diffThings(baseThing, newThing)
	//     if diff.isNotNilDiff() {
	//       // logic for when baseThing and newThing are different
	//     } else {
	//       // logic for when baseThing and newThing are the same
	//     }
	//
	// However, diffThings could still return a (diffType)(nil) value, which
	// would cause the attempt to call isNotNilDiff to panic. So alas, we need
	// to first check if diff != nil, and then further call diff.isNotNilDiff()
	// to check if the diff is actually nil.
	//
	// For readability, the top level "isNotNilDiff" function attempts to wrap
	// this unintuitive behavior into a more ergonomic check if a diffType
	// variable is actually nil.
	diffType interface {
		isNotNilDiff() bool
	}
)

func (d *CollectionDiff[K]) isNotNilDiff() bool {
	return d != nil
}

func (d *CollectionDiff[K]) Attrs() scriptrt.StarDict {
	itemsChanged := map[K]any{}
	for _, key := range workflow.DeterministicKeys(d.ItemsChanged) {
		itemsChanged[key] = d.ItemsChanged[key]
	}
	var errs []string
	for _, err := range d.Errors {
		errs = append(errs, err.Error())
	}
	return scriptrt.StarDict{
		"keys_added":    scriptrt.MakeStarValue("The keys that were added", d.KeysAdded),
		"keys_removed":  scriptrt.MakeStarValue("The keys that were removed", d.KeysRemoved),
		"items_changed": scriptrt.MakeStarValue("The items that were changed", itemsChanged),
		"errors":        scriptrt.MakeStarValue("The errors that occurred", errs),
	}
}

func (d *ValueDiff[V]) isNotNilDiff() bool {
	return d != nil
}

func (d *ValueDiff[V]) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"base_value": scriptrt.MakeStarValue("The base value", d.BaseValue),
		"new_value":  scriptrt.MakeStarValue("The new value", d.NewValue),
	}
}

func isNotNilDiff(d diffType) bool {
	return d != nil && d.isNotNilDiff()
}

func diffValues[V cmp.Ordered](baseValue V, newValue V) *ValueDiff[V] {
	if baseValue != newValue {
		return &ValueDiff[V]{
			BaseValue: baseValue,
			NewValue:  newValue,
		}
	}
	return nil
}

func diffMapsWithFunc[K cmp.Ordered, V any](
	baseMap map[K]V,
	newMap map[K]V,
	diffValuesFunc func(base V, new V) (diffType, error),
	strict bool,
) (*CollectionDiff[K], error) {
	diff := CollectionDiff[K]{}
	itemsChanged := map[K]diffType{}

	baseKeys := workflow.DeterministicKeys(baseMap)
	slices.Sort(baseKeys)
	newKeys := workflow.DeterministicKeys(newMap)
	slices.Sort(newKeys)

	baseKeyIndex := 0
	newKeyIndex := 0
	for {
		baseKeysExhausted := baseKeyIndex == len(baseKeys)
		newKeysExhausted := newKeyIndex == len(newKeys)

		var baseKey K
		if !baseKeysExhausted {
			baseKey = baseKeys[baseKeyIndex]
		}
		var newKey K
		if !newKeysExhausted {
			newKey = newKeys[newKeyIndex]
		}

		if baseKeysExhausted && newKeysExhausted {
			break
		} else if baseKeysExhausted {
			diff.KeysAdded = append(diff.KeysAdded, newKey)
			newKeyIndex++
		} else if newKeysExhausted {
			diff.KeysRemoved = append(diff.KeysRemoved, baseKey)
			baseKeyIndex++
		} else if baseKey > newKey {
			diff.KeysAdded = append(diff.KeysAdded, newKey)
			newKeyIndex++
		} else if baseKey < newKey {
			diff.KeysRemoved = append(diff.KeysRemoved, baseKey)
			baseKeyIndex++
		} else {
			baseValue := baseMap[baseKey]
			newValue := newMap[newKey]

			valueDiff, err := diffValuesFunc(baseValue, newValue)
			if err != nil {
				diffErr := fmt.Errorf("failed to diff values for key %v: %w", baseKey, err)
				if strict {
					return nil, diffErr
				}
				diff.Errors = append(diff.Errors, diffErr)
			}
			if isNotNilDiff(valueDiff) {
				itemsChanged[baseKey] = valueDiff
			}
			baseKeyIndex++
			newKeyIndex++
		}
	}
	if len(itemsChanged) > 0 {
		diff.ItemsChanged = itemsChanged
	}

	if len(diff.KeysAdded) > 0 || len(diff.KeysRemoved) > 0 || len(diff.ItemsChanged) > 0 || len(diff.Errors) > 0 {
		return &diff, nil
	}
	return nil, nil
}

func diffUnorderedSlicesWithFunc[K cmp.Ordered, T any](
	baseSlice []T,
	newSlice []T,
	keyFunc func(T) K,
	diffValuesFunc func(base T, new T) (diffType, error),
	strict bool,
) (*CollectionDiff[K], error) {
	errs := []error{}

	baseElementsMap := map[K]T{}
	for _, baseElement := range baseSlice {
		key := keyFunc(baseElement)
		if _, ok := baseElementsMap[key]; ok {
			dupeErr := fmt.Errorf("duplicate base element key: %v", key)
			if strict {
				return nil, dupeErr
			}
			errs = append(errs, dupeErr)
		}
		baseElementsMap[key] = baseElement
	}

	newElementsMap := map[K]T{}
	for _, newElement := range newSlice {
		key := keyFunc(newElement)
		if _, ok := newElementsMap[key]; ok {
			dupeErr := fmt.Errorf("duplicate new element key: %v", key)
			if strict {
				return nil, dupeErr
			}
			errs = append(errs, dupeErr)
		}
		newElementsMap[key] = newElement
	}

	diff, err := diffMapsWithFunc(baseElementsMap, newElementsMap, diffValuesFunc, strict)
	if err != nil {
		return nil, fmt.Errorf("failed to diff slices: %w", err)
	}

	if !strict && len(errs) > 0 {
		diffWithErrors := &CollectionDiff[K]{
			Errors: errs,
		}
		if diff != nil {
			diffWithErrors.KeysAdded = diff.KeysAdded
			diffWithErrors.KeysRemoved = diff.KeysRemoved
			diffWithErrors.ItemsChanged = diff.ItemsChanged
			diffWithErrors.Errors = append(diffWithErrors.Errors, diff.Errors...)
		}
		diff = diffWithErrors
	}

	return diff, nil
}

func diffUnorderedSlices[T cmp.Ordered](baseSlice []T, newSlice []T, strict bool) (*CollectionDiff[T], error) {
	return diffUnorderedSlicesWithFunc(
		baseSlice,
		newSlice,
		func(element T) T {
			return element
		},
		func(baseElement T, newElement T) (diffType, error) {
			return diffValues(baseElement, newElement), nil
		},
		strict,
	)
}

func diffStructs(fieldDiffMap map[string]diffType) (*CollectionDiff[string], error) {
	diffs := map[string]diffType{}
	for _, key := range workflow.DeterministicKeys(fieldDiffMap) {
		value := fieldDiffMap[key]
		if isNotNilDiff(value) {
			diffs[key] = value
		}
	}
	if len(diffs) > 0 {
		return &CollectionDiff[string]{
			ItemsChanged: diffs,
		}, nil
	}
	return nil, nil
}
