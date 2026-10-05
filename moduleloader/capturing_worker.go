// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package moduleloader

import (
	"fmt"
	"reflect"
	"strings"
)

const dynamicWorkflowFunctionShapes = "func(workflow.Context, InputStruct) (*OutputStruct, error), func(workflow.Context) (*OutputStruct, error), or func(workflow.Context) error"

// capturingWorker implements worker.Worker by recording RegisterActivity and
// RegisterWorkflow calls into maps. All other methods are no-ops.
// This allows modules that register against a worker.Worker to be used with
// the dynamic module loader, which needs the registrations as maps. Captured
// workflows must use one of the shapes supported by DynamicWorkflowDefinition.
type capturingWorker struct {
	activities map[string]any
	workflows  map[string]any
}

func newCapturingWorker() *capturingWorker {
	return &capturingWorker{
		activities: map[string]any{},
		workflows:  map[string]any{},
	}
}

func (cw *capturingWorker) RegisterActivity(activityName string, act any) {
	cw.activities[activityName] = act
}

func (cw *capturingWorker) RegisterWorkflow(workflowName string, wf any) {
	fnType := reflect.TypeOf(wf)
	if validateWorkflowFuncType(fnType) != nil && validateNoInputWorkflowFuncType(fnType) != nil {
		got := "<nil>"
		if fnType != nil {
			got = fnType.String()
		}
		panic(fmt.Sprintf("dynamic workflow %q has unsupported function shape %s; expected %s", workflowName, got, dynamicWorkflowFunctionShapes))
	}
	cw.workflows[workflowName] = wf
}

func (cw *capturingWorker) RegisterDynamicActivity(any) {}
func (cw *capturingWorker) RegisterDynamicWorkflow(any) {}
func (cw *capturingWorker) Run(<-chan any) error        { return nil }
func (cw *capturingWorker) Start() (func(), error)      { return func() {}, nil }
func (cw *capturingWorker) Stop()                       {}
func (cw *capturingWorker) TaskQueue() string           { return "" }

// StrippedActivities returns a copy of the captured activities map with the
// "moduleName/" prefix removed from each key. Activities are registered with
// full names (e.g. "teleport/do_thing") but Activities.Get expects short names
// (e.g. "do_thing").
func (cw *capturingWorker) StrippedActivities(moduleName string) map[string]any {
	return stripPrefix(cw.activities, moduleName+"/")
}

// StrippedWorkflows returns a copy of the captured workflows map with the
// "moduleName/" prefix removed from each key.
func (cw *capturingWorker) StrippedWorkflows(moduleName string) map[string]any {
	return stripPrefix(cw.workflows, moduleName+"/")
}

func stripPrefix(m map[string]any, prefix string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[strings.TrimPrefix(k, prefix)] = v
	}
	return out
}
