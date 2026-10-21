// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// jiraFake is a running Jira simulator connection. Unlike test.http_fake it
// keeps the work items, comments and properties a script writes, so a script
// reads back its own writes.
type jiraFake struct {
	connection, module, config string
}

func (e *execution) jira(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if e.loading != 0 {
		return nil, errors.New("create Jira simulators inside test functions, not during module loading")
	}
	var connection string
	if err := starlark.UnpackArgs("test.jira", args, kwargs, "connection", &connection); err != nil {
		return nil, err
	}
	simulators := jiraSimulators()
	serve, ok := simulators[connection]
	if !ok {
		return nil, fmt.Errorf("test.jira: no Jira simulator connection %q (available: %s)", connection, strings.Join(slices.Sorted(maps.Keys(simulators)), ", "))
	}
	module, config, stop, err := serve(func(format string, args ...any) { e.logger.Error(fmt.Sprintf(format, args...)) })
	if err != nil {
		return nil, fmt.Errorf("test.jira: %w", err)
	}
	e.closers = append(e.closers, stop)
	return &jiraFake{connection: connection, module: module, config: config}, nil
}

// environmentJira reads test.environment's jira argument, one test.jira
// connection or a list of them, as simulators keyed by connection.
func environmentJira(value starlark.Value) (map[string]testenv.Simulator, error) {
	values := []starlark.Value{value}
	if list, ok := value.(*starlark.List); ok {
		values = slices.Collect(list.Elements())
	}
	simulators := map[string]testenv.Simulator{}
	for _, item := range values {
		fake, ok := item.(*jiraFake)
		if !ok {
			return nil, fmt.Errorf("jira must come from test.jira, got %s", item.Type())
		}
		name := "jira_" + fake.connection
		if _, ok := simulators[name]; ok {
			return nil, fmt.Errorf("Jira connection %s given twice", fake.connection)
		}
		simulators[name] = fake
	}
	return simulators, nil
}

// Start gives the environment the config of the already running simulator.
func (f *jiraFake) Start(context.Context) (string, string, func() error, error) {
	return f.module, f.config, nil, nil
}

func (f *jiraFake) String() string        { return "<jira fake " + f.connection + ">" }
func (f *jiraFake) Type() string          { return "jira_fake" }
func (f *jiraFake) Freeze()               {}
func (f *jiraFake) Truth() starlark.Bool  { return starlark.True }
func (f *jiraFake) Hash() (uint32, error) { return 0, errors.New("unhashable type: jira_fake") }
