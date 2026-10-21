// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jql

import (
	"errors"
	"fmt"
	"iter"
	"slices"
	"time"
)

type query struct {
	filter expression
}

type Query[T FieldSource] struct {
	query
}

func (q Query[T]) Match(source FieldSource) (bool, error) {
	if q.filter.fn == nil {
		return true, nil
	}
	return q.filter.AsBoolean(source)
}

func (q Query[T]) Filter(fieldSources iter.Seq[T]) (iter.Seq[T], error) {
	var results []T
	for f := range fieldSources {
		ok, err := q.Match(f)
		if err != nil {
			return nil, err
		}
		if ok {
			results = append(results, f)
		}
	}
	return slices.Values(results), nil
}

func (q Query[T]) String() string {
	return q.filter.String()
}

type FieldEvent struct {
	Value any
	At    time.Time
	By    string
}

type FieldHistory []FieldEvent

func (fh FieldHistory) Sort() FieldHistory {
	slices.SortStableFunc(fh, func(a, b FieldEvent) int {
		return a.At.Compare(b.At)
	})
	return fh
}

type FieldSource interface {
	FieldValue(fieldName string) (any, error)
	FieldHistory(fieldName string) (FieldHistory, error)
}

type expression struct {
	operator    Operator
	left, right any
	predicates  predicates
	fn          func(obj FieldSource) (bool, error)
}

func (e expression) AsString(source FieldSource) (string, error) {
	return "", errors.New("expression cannot be evaluated as string")
}

func (e expression) AsDateTime(source FieldSource) (time.Time, error) {
	return time.Time{}, errors.New("expression cannot be evaluated as datetime")
}

func (e expression) AsNumber(source FieldSource) (float64, error) {
	return 0, errors.New("expression cannot be evaluated as number")
}

func (e expression) AsBoolean(source FieldSource) (bool, error) {
	return e.fn(source)
}

func (e expression) String() string {
	var operands []any
	if e.left != nil {
		operands = append(operands, e.left)
	}
	if e.right != nil {
		operands = append(operands, e.right)
	}

	opName, ok := keywords[int(e.operator)]
	if !ok {
		opName = fmt.Sprint(e.operator)
	}

	switch len(operands) {
	case 0:
		return opName + e.predicates.String()
	case 1:
		return fmt.Sprintf("%s %+v", opName, operands[0]) + e.predicates.String()
	case 2:
		return fmt.Sprintf("%+v %s %+v", operands[0], opName, operands[1]) + e.predicates.String()
	}
	return fmt.Sprintf("%s %+v", opName, operands) + e.predicates.String()
}
