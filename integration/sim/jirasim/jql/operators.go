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

func newConjunction(op Operator, left expression, right expression) expression {
	expr := expression{
		operator: op,
		left:     left,
		right:    right,
	}

	switch op {
	case OperatorAND:
		expr.fn = func(obj FieldSource) (bool, error) {
			ok, err := expr.left.(expression).AsBoolean(obj)
			if err != nil {
				return false, err
			}
			if !ok {
				return false, nil
			}
			return expr.right.(expression).AsBoolean(obj)
		}
	case OperatorOR:
		expr.fn = func(obj FieldSource) (bool, error) {
			ok, err := expr.left.(expression).AsBoolean(obj)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
			return expr.right.(expression).AsBoolean(obj)
		}
	}
	return expr
}

func newUnary(op Operator, operand expression) expression {
	expr := expression{
		operator: op,
		left:     operand,
	}
	switch op {
	case OperatorNOT:
		expr.fn = func(obj FieldSource) (bool, error) {
			ok, err := expr.left.(expression).AsBoolean(obj)
			if err != nil {
				return false, err
			}
			return !ok, nil
		}
	}
	return expr
}

func newComparison(op Operator, left string, right ...rval2) expression {
	expr := expression{
		operator: op,
		left:     left,
		right:    right,
	}

	switch op {
	case OperatorEQ:
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			return rvalOps{obj}.Equal(value, expr.right.([]rval2)...)
		}
	case OperatorGT:
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			rightVals := expr.right.([]rval2)
			if len(rightVals) == 0 {
				return false, nil
			}
			return rvalOps{obj}.GreaterThan(value, rightVals[0])
		}
	case OperatorGTE:
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			rightVals := expr.right.([]rval2)
			if len(rightVals) == 0 {
				return false, nil
			}
			return rvalOps{obj}.GreaterThanEqual(value, rightVals[0])
		}
	case OperatorLT:
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			rightVals := expr.right.([]rval2)
			if len(rightVals) == 0 {
				return false, nil
			}
			return rvalOps{obj}.LessThan(value, rightVals[0])
		}
	case OperatorLTE:
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			rightVals := expr.right.([]rval2)
			if len(rightVals) == 0 {
				return false, nil
			}
			return rvalOps{obj}.LessThanEqual(value, rightVals[0])
		}
	case OperatorIS:
		// is only supports EMPTY and NULL, we'll treat those as the same.
		// when doing comparisons, empty/null is the default value for the type.
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			return rvalOps{obj}.IsEmptyOrNull(value)
		}
	case OperatorCONTAINS:
		expr.fn = func(obj FieldSource) (bool, error) {
			value, err := obj.FieldValue(expr.left.(string))
			if err != nil {
				return false, err
			}
			rightVals := expr.right.([]rval2)
			if len(rightVals) == 0 {
				return false, nil
			}
			return rvalOps{obj}.Contains(value, rightVals[0])
		}
	}

	return expr
}

func newPredicated(op Operator, left string, right []rval2, predicates predicates) expression {
	expr := expression{
		operator:   op,
		left:       left,
		right:      right,
		predicates: predicates,
	}

	switch op {
	case OperatorWAS:
		expr.fn = func(obj FieldSource) (bool, error) {
			history, err := obj.FieldHistory(expr.left.(string))
			if err != nil {
				return false, err
			}
			for i, event := range history.Sort() {
				ok, err := rvalOps{obj}.Equal(event.Value, expr.right.([]rval2)...)
				if err != nil {
					return false, err
				}
				if ok {
					ok, err = predicates.Match(obj, history, i)
					if err != nil {
						return false, err
					}
					if ok {
						return true, nil
					}
				}
			}
			return false, nil
		}
	case OperatorCHANGED:
		expr.fn = func(obj FieldSource) (bool, error) {
			history, err := obj.FieldHistory(expr.left.(string))
			if err != nil {
				return false, err
			}
			if len(history) == 0 {
				return false, err
			}
			history = history.Sort()
			ok, err := predicates.Match(obj, history, 0)
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
			return false, nil
		}
	}

	return expr
}
