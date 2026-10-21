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
	"fmt"
	"strings"
)

type dateRange struct {
	from rval2
	to   rval2
}

type predicates struct {
	after  rval2
	before rval2
	by     []rval2
	during *dateRange
	from   rval2
	on     rval2
	to     rval2
}

func (p predicates) Match(source FieldSource, history []FieldEvent, index int) (bool, error) {
	event := history[index]
	if p.after != nil {
		ok, err := rvalOps{source}.GreaterThan(event.At, p.after)
		if err != nil || !ok {
			return false, err
		}
	}
	if p.before != nil {
		ok, err := rvalOps{source}.LessThan(event.At, p.before)
		if err != nil || !ok {
			return false, err
		}
	}
	if p.on != nil {
		ok, err := rvalOps{source}.Equal(event.At, p.on)
		if err != nil || !ok {
			return false, err
		}
	}
	if p.by != nil {
		ok, err := rvalOps{source}.Equal(event.By, p.by...)
		if err != nil || !ok {
			return false, err
		}
	}
	if p.to != nil {
		ok, err := rvalOps{source}.Equal(event.Value, p.to)
		if err != nil || !ok {
			return false, err
		}
	}
	if p.during != nil {
		ok, err := rvalOps{source}.GreaterThanEqual(event.At, p.during.from)
		if err != nil || !ok {
			return false, err
		}
		ok, err = rvalOps{source}.LessThanEqual(event.At, p.during.to)
		if err != nil || !ok {
			return false, err
		}
	}
	if p.from != nil {
		if index == len(history)-1 {
			return false, nil
		}
		prev := history[index+1]
		ok, err := rvalOps{source}.Equal(prev.Value, p.from)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func (p predicates) String() string {
	var sb strings.Builder

	write := func(name string, value rval2) {
		if value != nil {
			fmt.Fprintf(&sb, " %s %s", name, value)
		}
	}

	writeList := func(name string, values ...rval2) {
		if len(values) > 0 {
			if len(values) > 1 {
				fmt.Fprintf(&sb, " %s(", name)
				for i, v := range values {
					if i != 0 {
						sb.WriteString(",")
						fmt.Fprint(&sb, v)
					}
				}
				sb.WriteString(")")
				return
			}
			fmt.Fprintf(&sb, " %s %s", name, values[0])
		}
	}

	write("AFTER", p.after)
	write("BEFORE", p.before)
	if p.during != nil {
		fmt.Fprintf(&sb, " DURING(%s, %s)", p.during.from, p.during.to)
	}
	write("ON", p.on)
	writeList("BY", p.by...)
	write("FROM", p.from)
	write("TO", p.to)

	return sb.String()
}
