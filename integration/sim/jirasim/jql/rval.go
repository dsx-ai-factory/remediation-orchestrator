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
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

type rval2 interface {
	AsString(source FieldSource) (string, error)
	AsDateTime(source FieldSource) (time.Time, error)
	AsNumber(source FieldSource) (float64, error)
	AsBoolean(source FieldSource) (bool, error)
}

type RVal struct{ any }

func (r *RVal) String() string {
	return fmt.Sprint(r.any)
}

func (r *RVal) AsString(source FieldSource) (string, error) {
	if rv, ok := r.any.(rval2); ok {
		return rv.AsString(source)
	}
	if r.any == nil {
		return "", nil
	}
	if s, ok := r.any.(string); ok {
		return s, nil
	}
	if s, ok := r.any.(fmt.Stringer); ok {
		return s.String(), nil
	}
	return "", errors.New("unable to convert rval to string")
}

func (r *RVal) AsDateTime(source FieldSource) (time.Time, error) {
	if rv, ok := r.any.(rval2); ok {
		return rv.AsDateTime(source)
	}
	if r.any == nil {
		return time.Time{}, nil
	}
	return atlassian.CoerceToDateTime(r.any)
}

func (r *RVal) AsNumber(source FieldSource) (float64, error) {
	if rv, ok := r.any.(rval2); ok {
		return rv.AsNumber(source)
	}
	if r.any == nil {
		return 0, nil
	}
	return atlassian.CoerceToNumber(r.any)
}

func (r *RVal) AsBoolean(source FieldSource) (bool, error) {
	if rv, ok := r.any.(rval2); ok {
		return rv.AsBoolean(source)
	}
	if r.any == nil {
		return false, nil
	}
	switch v := r.any.(type) {
	case bool:
		return v, nil
	case string:
		return strconv.ParseBool(v)
	case int:
		return v != 0, nil
	case float64:
		return v != 0, nil
	default:
		return false, fmt.Errorf("could not convert %v to bool", r.any)
	}
}

type RFunc struct {
	name string
	fn   func(source FieldSource) (any, error)
}

func (r *RFunc) AsString(source FieldSource) (string, error) {
	v, err := r.fn(source)
	if err != nil {
		return "", err
	}
	return (&RVal{v}).AsString(source)
}

func (r *RFunc) AsDateTime(source FieldSource) (time.Time, error) {
	v, err := r.fn(source)
	if err != nil {
		return time.Time{}, err
	}
	return (&RVal{v}).AsDateTime(source)
}

func (r *RFunc) AsNumber(source FieldSource) (float64, error) {
	v, err := r.fn(source)
	if err != nil {
		return 0, err
	}
	return (&RVal{v}).AsNumber(source)
}

func (r *RFunc) AsBoolean(source FieldSource) (bool, error) {
	v, err := r.fn(source)
	if err != nil {
		return false, err
	}
	return (&RVal{v}).AsBoolean(source)
}

func (r *RFunc) String() string {
	return r.name
}

type rvalOps struct {
	source FieldSource
}

func (o rvalOps) Equal(left any, rights ...rval2) (bool, error) {
	// JIRA treats "resolution = Unresolved" as "resolution is EMPTY" — a nil
	// field value means the issue is unresolved.  Match if any right side is
	// the special keyword "Unresolved" (case-insensitive).
	if left == nil {
		for _, right := range rights {
			r, err := right.AsString(o.source)
			if err != nil {
				continue
			}
			if strings.EqualFold(r, "Unresolved") {
				return true, nil
			}
		}
		return false, nil
	}
	for _, right := range rights {
		switch l := left.(type) {
		case bool:
			r, err := right.AsBoolean(o.source)
			if err != nil {
				return false, err
			}
			if l == r {
				return true, nil
			}
		case float64:
			r, err := right.AsNumber(o.source)
			if err != nil {
				return false, err
			}
			if l == r {
				return true, nil
			}
		case string:
			r, err := right.AsString(o.source)
			if err != nil {
				return false, err
			}
			if strings.EqualFold(l, r) {
				return true, nil
			}
		case []string:
			// Field sources may emit multiple equivalent identifiers (e.g.
			// issuetype as {id, name}) so JQL can match either form, mirroring
			// real Jira which accepts `issuetype = 10001` or `issuetype = "Bug"`.
			r, err := right.AsString(o.source)
			if err != nil {
				return false, err
			}
			for _, v := range l {
				if strings.EqualFold(v, r) {
					return true, nil
				}
			}
		case time.Time:
			r, err := right.AsDateTime(o.source)
			if err != nil {
				return false, err
			}
			if l.Equal(r) {
				return true, nil
			}
		default:
			return false, fmt.Errorf("unsupported data type %T", l)
		}
	}
	return false, nil
}

func (o rvalOps) GreaterThan(left any, right rval2) (bool, error) {
	switch l := left.(type) {
	case bool:
		r, err := right.AsBoolean(o.source)
		if err != nil {
			return false, err
		}
		return l && !r, nil
	case float64:
		r, err := right.AsNumber(o.source)
		if err != nil {
			return false, err
		}
		return l > r, nil
	case string:
		r, err := right.AsString(o.source)
		if err != nil {
			return false, err
		}
		return strings.ToLower(l) > strings.ToLower(r), nil
	case time.Time:
		r, err := right.AsDateTime(o.source)
		if err != nil {
			return false, err
		}
		return l.After(r), nil
	default:
		return false, fmt.Errorf("unsupported data type %T", l)
	}
}

func (o rvalOps) GreaterThanEqual(left any, right rval2) (bool, error) {
	switch l := left.(type) {
	case bool:
		_, err := right.AsBoolean(o.source)
		if err != nil {
			return false, err
		}
		return l, nil
	case float64:
		r, err := right.AsNumber(o.source)
		if err != nil {
			return false, err
		}
		return l >= r, nil
	case string:
		r, err := right.AsString(o.source)
		if err != nil {
			return false, err
		}
		return strings.ToLower(l) >= strings.ToLower(r), nil
	case time.Time:
		r, err := right.AsDateTime(o.source)
		if err != nil {
			return false, err
		}
		return l.Equal(r) || l.After(r), nil
	default:
		return false, fmt.Errorf("unsupported data type %T", l)
	}
}

func (o rvalOps) LessThan(left any, right rval2) (bool, error) {
	switch l := left.(type) {
	case bool:
		r, err := right.AsBoolean(o.source)
		if err != nil {
			return false, err
		}
		return !l && r, nil
	case float64:
		r, err := right.AsNumber(o.source)
		if err != nil {
			return false, err
		}
		return l < r, nil
	case string:
		r, err := right.AsString(o.source)
		if err != nil {
			return false, err
		}
		return strings.ToLower(l) < strings.ToLower(r), nil
	case time.Time:
		r, err := right.AsDateTime(o.source)
		if err != nil {
			return false, err
		}
		return l.Before(r), nil
	default:
		return false, fmt.Errorf("unsupported data type %T", l)
	}
}

func (o rvalOps) LessThanEqual(left any, right rval2) (bool, error) {
	switch l := left.(type) {
	case bool:
		r, err := right.AsBoolean(o.source)
		if err != nil {
			return false, err
		}
		return r, nil
	case float64:
		r, err := right.AsNumber(o.source)
		if err != nil {
			return false, err
		}
		return l <= r, nil
	case string:
		r, err := right.AsString(o.source)
		if err != nil {
			return false, err
		}
		return strings.ToLower(l) <= strings.ToLower(r), nil
	case time.Time:
		r, err := right.AsDateTime(o.source)
		if err != nil {
			return false, err
		}
		return l.Equal(r) || l.Before(r), nil
	default:
		return false, fmt.Errorf("unsupported data type %T", l)
	}
}

func (o rvalOps) IsEmptyOrNull(left any) (bool, error) {
	if left == nil {
		return true, nil
	}
	switch l := left.(type) {
	case bool:
		return !l, nil
	case float64:
		return l == 0, nil
	case string:
		return l == "", nil
	case time.Time:
		return l.IsZero(), nil
	default:
		return false, fmt.Errorf("unsupported data type %T", l)
	}
}

func (o rvalOps) Contains(left any, right rval2) (bool, error) {
	// this doesn't correctly handle the "text" field, which is really several fields.
	// see: https://support.atlassian.com/jira-service-management-cloud/docs/jql-fields/#Text
	switch l := left.(type) {
	case string:
		r, err := right.AsString(o.source)
		if err != nil {
			return false, err
		}
		return strings.Contains(strings.ToLower(l), strings.ToLower(r)), nil
	default:
		return false, fmt.Errorf("unsupported data type %T", l)
	}
}
