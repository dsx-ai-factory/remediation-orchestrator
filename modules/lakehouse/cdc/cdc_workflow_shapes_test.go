// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

import (
	"reflect"
	"testing"

	"go.temporal.io/sdk/workflow"
)

// The multitenant dynamic module loader (moduleloader/capturing_worker.go)
// PANICS at registration for any workflow not shaped
//
//	func(workflow.Context) error
//	func(workflow.Context) (*OutputStruct, error)
//	func(workflow.Context, InputStruct) (*OutputStruct, error)
//
// — and that panic fires while loading the tenant config, taking down every
// request on the deployment. The local
// e2e rig runs the STATIC loader, which accepts looser shapes, so this test is
// the only pre-deploy guard. It mirrors the dynamic loader's reflect checks
// (which cannot be imported here: moduleloader depends on this package).
func TestDynamicLoaderWorkflowShapes(t *testing.T) {
	mod := &Service{}
	workflows := map[string]any{
		CDCManagerWorkflowName:       mod.cdcManagerWorkflow,
		CDCStagerWorkflowName:        mod.cdcStagerWorkflow,
		CDCApplierWorkflowName:       mod.cdcApplierWorkflow,
		CDCPrepareSourceWorkflowName: mod.cdcPrepareSourceWorkflow,
		CDCCleanSourceWorkflowName:   mod.cdcCleanSourceWorkflow,
		CDCRepairWorkflowName:        mod.cdcRepairWorkflow,
	}
	ctxType := reflect.TypeFor[workflow.Context]()
	errType := reflect.TypeFor[error]()
	for name, wf := range workflows {
		fn := reflect.TypeOf(wf)
		if fn == nil || fn.Kind() != reflect.Func {
			t.Errorf("%s: not a function", name)
			continue
		}
		ok := false
		switch fn.NumIn() {
		case 1: // func(ctx) error | func(ctx) (*Out, error)
			ok = fn.In(0) == ctxType &&
				((fn.NumOut() == 1 && fn.Out(0) == errType) ||
					(fn.NumOut() == 2 && isPtrToStruct(fn.Out(0)) && fn.Out(1) == errType))
		case 2: // func(ctx, InStruct) (*Out, error)
			ok = fn.In(0) == ctxType && fn.In(1).Kind() == reflect.Struct &&
				fn.NumOut() == 2 && isPtrToStruct(fn.Out(0)) && fn.Out(1) == errType
		}
		if !ok {
			t.Errorf("%s: shape %s is rejected by the dynamic module loader", name, fn)
		}
	}
}

func isPtrToStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Pointer && t.Elem().Kind() == reflect.Struct
}
