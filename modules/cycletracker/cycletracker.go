// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cycletracker

import (
	"errors"
	"log/slog"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

func NewModule() *cycleTrackerModule {
	return &cycleTrackerModule{}
}

type cycleTrackerModule struct{}

func (em *cycleTrackerModule) Doc() string {
	return "A module for tracking cycles."
}

func (em *cycleTrackerModule) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	// this module is created for each scriptrt.Runtime
	// which innately lives solely within a temporal context
	// we can reinit count here each time

	count := 0

	return scriptrt.StarDict{
		"increment": scriptrt.MakeStarFn(
			"Increment the count.",
			[]scriptrt.Param{},
			[]scriptrt.Return{},
			func(t *starlark.Thread) error {
				count += 1
				return nil
			},
		),
		"get": scriptrt.MakeStarFn(
			"Get the count.",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "count", Doc: "The current count."},
			},
			func(t *starlark.Thread) (int, error) {
				return count, nil
			},
		),
		"fail_if": scriptrt.MakeStarFn(
			"Fail if the count is greater than the given number.",
			[]scriptrt.Param{
				{Name: "num", Doc: "The number to compare the count to."},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, num int) error {
				if count > num {
					return errors.New("cycletracker fail_if triggered")
				}
				return nil
			},
		),
		"reset": scriptrt.MakeStarFn(
			"Reset the count.",
			[]scriptrt.Param{},
			[]scriptrt.Return{},
			func(t *starlark.Thread) error {
				count = 0
				return nil
			},
		),
	}
}
