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
	"errors"
	"fmt"
	"reflect"
	"slices"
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

// checkPrefixes rejects registrations the dynamic router can never dispatch.
// The router splits a Temporal type name on its first slash and looks the
// left part up among the loaded specs, so something captured while building
// moduleName but registered as "other/fn" resolves to a module that is not
// loaded, and StrippedActivities would carry the mismatch through unchanged.
// Two shapes are tolerated: a slash-less workflow name is accepted unchecked,
// since bare names are how legacy workflow types and module-internal
// schedules are registered and only the config types that declare
// LegacyWorkflowNames know which of them route; and a foreign activity prefix
// whose function is also registered under this module's own prefix is the
// RegisterRenamedActivity alias (see isLegacyAlias). Workflows have no rename
// helper and each is registered under one name, so a foreign workflow prefix
// is always refused. This runs on every dynamic dispatch, so the happy path
// stays a linear scan and only offenders are sorted, for a stable message.
func (cw *capturingWorker) checkPrefixes(moduleName string) error {
	own := moduleName + "/"
	var bad []string
	for key := range cw.activities {
		if strings.HasPrefix(key, own) || isLegacyAlias(cw.activities, key, moduleName) {
			continue
		}
		bad = append(bad, "activity\x00"+key)
	}
	for key := range cw.workflows {
		if !strings.Contains(key, "/") || strings.HasPrefix(key, own) {
			continue
		}
		bad = append(bad, "workflow\x00"+key)
	}
	if len(bad) == 0 {
		return nil
	}
	slices.Sort(bad)
	errs := make([]error, 0, len(bad))
	for _, entry := range bad {
		kind, key, _ := strings.Cut(entry, "\x00")
		errs = append(errs, namespaceError(kind, key, moduleName))
	}
	return errors.Join(errs...)
}

// isLegacyAlias reports whether key has the RegisterRenamedActivity shape: the
// same function registered under this module's prefix with the same short
// name. The legacy type name stays registered so histories that recorded it
// before the rename keep resolving on a static worker; nothing in a spec can
// make it routable here, so it is tolerated rather than reported. Function
// identity is by code pointer, which is an approximation: closures from one
// function literal and method values on different receivers share a pointer,
// so an unrelated function under a foreign prefix could slip through.
func isLegacyAlias(registered map[string]any, key, moduleName string) bool {
	// A bare key has no short name: Cut leaves it empty, the lookup is for
	// "module/", and nothing canonical matches.
	_, short, _ := strings.Cut(key, "/")
	canonical, ok := registered[moduleName+"/"+short]
	return ok && sameFunc(canonical, registered[key])
}

func sameFunc(a, b any) bool {
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	return va.Kind() == reflect.Func && vb.Kind() == reflect.Func && va.Pointer() == vb.Pointer()
}

func namespaceError(kind, key, moduleName string) error {
	routed, _, hasSlash := strings.Cut(key, "/")
	if !hasSlash {
		return fmt.Errorf("spec %q registered %s %q without a module prefix; the dynamic router only dispatches %q", moduleName, kind, key, moduleName+"/<name>")
	}
	return fmt.Errorf("spec %q registered %s %q; the dynamic router would look up module %q, not %q", moduleName, kind, key, routed, moduleName)
}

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
